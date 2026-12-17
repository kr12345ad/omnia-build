package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/runtime/mail"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/task"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/tui-go/term"
)

func TestSubagentsPanelTreeAndPromptRunning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 120, 40)
	if h.session == nil || h.tasks == nil {
		t.Fatal("test host missing session or task pool")
	}
	sessionID := h.session.ID()
	ctx := task.WithRunSet(task.WithSessionID(context.Background(), sessionID), h.tasks)

	rootCancel := func() {}
	root := h.tasks.CreateAgentTask("root-tree", "Reviewer", "Review tree behavior", ctx, rootCancel)
	childCancel := func() {}
	child := h.tasks.CreateNestedAgentTask("child-tree", "root-tree", "Tester", "Check nested tests", ctx, childCancel)
	sideCancel := func() {}
	side := h.tasks.CreateNestedAgentTask("side-tree", "root-tree", "Auditor", "Check sibling branch", ctx, sideCancel)
	grandCancel := func() {}
	grand := h.tasks.CreateForegroundNestedAgentTask("grand-tree", "child-tree", "Scout", "Inspect grandchild", ctx, grandCancel)
	t.Cleanup(func() {
		rootCancel()
		childCancel()
		sideCancel()
		grandCancel()
	})
	root.SetIdentity("Reviewer", "sess-root")
	child.SetIdentity("Tester", "sess-child")
	side.SetIdentity("Auditor", "sess-side")
	grand.SetIdentity("Scout", "sess-grand")

	// Nested subagent creation is also reflected directly in the main transcript
	// as a live tree entry, not only inside the /subagents panel.
	h.addSubagentTreeNotice(child.GetStatus())
	h.addSubagentTreeNotice(side.GetStatus())
	h.addSubagentTreeNotice(grand.GetStatus())
	h.Engine().RenderNow()
	transcript := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"├─ Check nested tests", "└─ Check sibling branch", "│  └─ Inspect grandchild"} {
		if !strings.Contains(transcript, want) {
			t.Fatalf("main transcript missing nested tree entry %q:\n%s", want, transcript)
		}
	}
	if strings.Contains(transcript, "depth 2") || strings.Contains(transcript, "root-tree") {
		t.Fatalf("main transcript leaked internal tree/task labels:\n%s", transcript)
	}

	h.Submit("/subagents")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"Subagents", "Review tree behavior", "Check nested tests", "Check sibling branch", "Inspect grandchild", "├─", "└─"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("subagents tree missing %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "root-tree") || strings.Contains(screen, "child-tree") || strings.Contains(screen, "depth 1") {
		t.Fatalf("subagents panel leaked raw task IDs or depth labels:\n%s", screen)
	}
	h.dismissOverlay()

	// Queue a direct prompt to a running subagent through the mail broker.
	var got mail.Message
	cleanupRoute := mail.Register(child.GetID(), func(m mail.Message) bool {
		got = m
		return true
	})
	t.Cleanup(cleanupRoute)
	notice, err := h.promptSubagentTask(child.GetID(), "Focus on auth tests")
	if err != nil {
		t.Fatalf("promptSubagentTask: %v", err)
	}
	if !strings.Contains(notice, "queued") || got.To != child.GetID() || !strings.Contains(got.Content, "Focus on auth tests") {
		t.Fatalf("notice=%q mail=%+v", notice, got)
	}

	// The panel's prompt action opens the unmasked TextPrompt docked input.
	h.openSubagentPrompt(child.GetID())
	if h.layout.PromptSlot == nil || !h.layout.PromptSlot.Active() {
		t.Fatal("prompt input did not open in docked prompt slot")
	}
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Prompt Check nested tests") {
		t.Fatalf("prompt overlay missing title:\n%s", screen)
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'x'})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'y'})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	if !strings.Contains(got.Content, "xy") {
		t.Fatalf("prompt input did not deliver text: %+v", got)
	}
}

func TestOpeningSubagentShowsFullSessionViewAndPromptsDirectly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 120, 40)
	if h.session == nil || h.sessions == nil || h.tasks == nil {
		t.Fatal("test host missing session services")
	}
	ctx := task.WithRunSet(task.WithSessionID(context.Background(), h.session.ID()), h.tasks)
	cancel := func() {}
	worker := h.tasks.CreateAgentTask("full-view-task", "Reviewer", "Inspect auth flow", ctx, cancel)
	t.Cleanup(cancel)

	// Create the native child session with a transcript and a tool call so the
	// opened view exercises the full chat/tool renderer, not a summary.
	child, err := h.session.CreateChild(context.Background(), "spawn-call", session.CreateOptions{
		AgentID:    worker.GetID(),
		InitialCWD: h.cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	appendChild := func(events ...session.Event) {
		t.Helper()
		if err := child.Append(context.Background(), events...); err != nil {
			t.Fatal(err)
		}
	}
	u := core.UserMessage("Review the auth flow", nil)
	u.ID = "child-user-1"
	appendChild(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{u}}})
	appendChild(undoStartEvent(t, child))
	start := child.Head()
	call := core.ToolCall{ID: "child-tool-1", Name: "Bash", Input: `{"command":"go test ./auth"}`}
	a := core.AssistantMessage("Checking the auth tests.", "", []core.ToolCall{call})
	a.ID = "child-assistant-1"
	appendChild(session.Event{Source: &session.EventRef{Seq: start}, Payload: session.MessageAppendPayload{Messages: []ai.Message{a}}})
	tr := core.ToolResultMessage(core.ToolResult{ToolCallID: call.ID, ToolName: call.Name, Content: ai.TextContent("PASS\nok auth")})
	tr.ID = "child-tool-result-1"
	appendChild(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{tr}}})

	h.Submit("/subagents")
	h.Engine().RenderNow()
	// Enter on the selected subagent opens the full child-session UI instead
	// of a detail summary.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{
		"main session › Reviewer · Inspect auth flow",
		"esc main session",
		"Review the auth flow",
		"Checking the auth tests.",
		"go test ./auth",
	} {
		if !strings.Contains(screen, want) {
			t.Fatalf("subagent view missing %q:\n%s", want, screen)
		}
	}
	if h.subagentFocus == nil || h.subagentFocus.sessionID != child.ID() {
		t.Fatalf("subagent focus = %+v, want child %s", h.subagentFocus, child.ID())
	}
	if h.Engine().Focused() != h.Layout().Composer {
		t.Fatal("composer should be focused in subagent view")
	}

	// Tool output expands in place like the main transcript.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'e', Mod: term.ModCtrl})
	h.Engine().RenderNow()
	if expanded := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(expanded, "ok auth") {
		t.Fatalf("expanded subagent tool result missing:\n%s", expanded)
	}

	// Typing in the focused composer sends directly to the running subagent.
	var got mail.Message
	cleanupRoute := mail.Register(worker.GetID(), func(m mail.Message) bool {
		got = m
		return true
	})
	t.Cleanup(cleanupRoute)
	for _, r := range "focus on cookies" {
		h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: r})
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	if !strings.Contains(got.Content, "focus on cookies") {
		t.Fatalf("direct prompt not delivered: %+v", got)
	}
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "focus on cookies") {
		t.Fatalf("focused view missing optimistic prompt:\n%s", screen)
	}

	// Esc with an empty prompt returns to the parent transcript.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEscape})
	h.Engine().RenderNow()
	if h.subagentFocus != nil {
		t.Fatal("Esc did not exit subagent focus")
	}
	if screen := strings.Join(ht.ScreenLines(), "\n"); strings.Contains(screen, "esc main session") {
		t.Fatalf("subagent bar remained after exiting focus:\n%s", screen)
	}
	if h.Layout().SubagentBar.Visible() {
		t.Fatal("subagent bar should be hidden after exiting focus")
	}
}

func TestSubagentsPanelShowsFinishedSubagentsFromPersistedHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 120, 40)
	if h.session == nil || h.sessions == nil || h.tasks == nil {
		t.Fatal("test host missing session services")
	}
	// Create a child session and a persisted task log, but no live task in the
	// RunSet (simulating a restarted process where finished subagents should
	// still be inspectable).
	child, err := h.session.CreateChild(context.Background(), "spawn-old", session.CreateOptions{
		AgentID:    "finished-task",
		InitialCWD: h.cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	u := core.UserMessage("Audit the finished work", nil)
	u.ID = "old-child-user"
	if err := child.Append(context.Background(), session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{u}}}); err != nil {
		t.Fatal(err)
	}
	if err := child.Append(context.Background(), undoStartEvent(t, child)); err != nil {
		t.Fatal(err)
	}
	start := child.Head()
	a := core.AssistantMessage("Audit complete. No issues found.", "", nil)
	a.ID = "old-child-assistant"
	if err := child.Append(context.Background(), session.Event{
		Source:  &session.EventRef{Seq: start},
		Payload: session.MessageAppendPayload{Messages: []ai.Message{a}},
	}); err != nil {
		t.Fatal(err)
	}

	logDir := h.taskOutputsDir(h.session.ID())
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	log := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"event":"task.started","task_type":"agent","description":"Audit finished work","metadata":{"agent_name":"Reviewer"}}`, now),
		fmt.Sprintf(`{"timestamp":%q,"event":"agent.identity","metadata":{"agent_id":%q,"agent_name":"Reviewer"}}`, now, child.ID()),
		fmt.Sprintf(`{"timestamp":%q,"event":"task.output","content":"Audit complete. No issues found."}`, now),
		fmt.Sprintf(`{"timestamp":%q,"event":"task.completed","status":"completed","metadata":{"attempt":1,"error":""}}`, now),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "finished-task.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}

	h.Submit("/subagents")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"Subagents", "Audit finished work", "completed"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("subagents panel missing finished subagent %q:\n%s", want, screen)
		}
	}
	// Opening the completed historical subagent shows its full transcript.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"Audit the finished work", "Audit complete. No issues found."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("finished subagent view missing %q:\n%s", want, screen)
		}
	}
}

func TestSubagentsPanelStoppedPromptRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, _ := newTestHost(t, 100, 34)
	ctx := task.WithRunSet(task.WithSessionID(context.Background(), h.session.ID()), h.tasks)
	cancel := func() {}
	taskInst := h.tasks.CreateAgentTask("stopped-agent", "Reviewer", "Stopped work", ctx, cancel)
	t.Cleanup(cancel)
	_ = taskInst.KillAttempt(taskInst.GetStatus().Attempt)
	if _, err := h.promptSubagentTask("stopped-agent", "hello"); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("prompt stopped agent error = %v", err)
	}
}
