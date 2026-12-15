package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/runtime/mail"
	"github.com/genai-io/san/internal/task"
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
