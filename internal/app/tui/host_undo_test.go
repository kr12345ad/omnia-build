package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/snapshot"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestUndoCommandRevertsLastTurnAndShowsFlash(t *testing.T) {
	h, ht := newTestHost(t, 100, 30)
	ctx := context.Background()
	appendEvent := func(events ...session.Event) {
		t.Helper()
		if err := h.session.Append(ctx, events...); err != nil {
			t.Fatal(err)
		}
	}
	u1 := core.UserMessage("first", nil)
	u1.ID = "u1"
	appendEvent(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{u1}}})
	appendEvent(undoStartEvent(t, h.session))
	start1 := h.session.Head()
	a1 := core.AssistantMessage("answer one", "", nil)
	a1.ID = "a1"
	appendEvent(session.Event{Source: &session.EventRef{Seq: start1}, Payload: session.MessageAppendPayload{Messages: []ai.Message{a1}}})
	u2 := core.UserMessage("second", nil)
	u2.ID = "u2"
	appendEvent(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{u2}}})
	appendEvent(undoStartEvent(t, h.session))
	start2 := h.session.Head()
	a2 := core.AssistantMessage("answer two", "", nil)
	a2.ID = "a2"
	appendEvent(session.Event{Source: &session.EventRef{Seq: start2}, Payload: session.MessageAppendPayload{Messages: []ai.Message{a2}}})

	h.rebuildTranscriptFromSession()
	h.Submit("/undo")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "2 messages reverted") {
		t.Fatalf("screen missing undo count above composer:\n%s", screen)
	}
	snap := h.session.Snapshot()
	active := snap.Messages()
	if len(active) != 2 || active[0].ID != "u1" || active[1].ID != "a1" {
		t.Fatalf("active messages after undo = %+v", active)
	}
	if flash := h.layout.Wait.Flash(); flash != "2 messages reverted" {
		t.Fatalf("wait flash = %q", flash)
	}

	h.Submit("/undo")
	h.Engine().RenderNow()
	snap = h.session.Snapshot()
	if active := snap.Messages(); len(active) != 0 {
		t.Fatalf("active messages after second undo = %+v", active)
	}
	h.Submit("/undo")
	h.Engine().RenderNow()
	if flash := h.layout.Wait.Flash(); flash != "No messages to revert" {
		t.Fatalf("empty undo flash = %q", flash)
	}
}

func TestUndoCommandRollsBackToolFileChanges(t *testing.T) {
	h, ht := newTestHost(t, 100, 30)
	ctx := context.Background()
	if err := h.session.Save(ctx); err != nil {
		t.Fatal(err)
	}
	sessSnap := h.session.Snapshot()
	workspace := sessSnap.Identity().InitialCWD
	tracker := snapshot.TrackerForSession(h.session.Path(), workspace)
	if tracker == nil {
		t.Fatalf("no snapshot tracker for session path %q workspace %q", h.session.Path(), workspace)
	}
	existing := filepath.Join(workspace, "edited.txt")
	if err := os.WriteFile(existing, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existing, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(workspace, "created.txt")
	if err := os.WriteFile(created, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.Record("call-write", before, after); err != nil {
		t.Fatal(err)
	}

	appendEvent := func(events ...session.Event) {
		t.Helper()
		if err := h.session.Append(ctx, events...); err != nil {
			t.Fatal(err)
		}
	}
	u := core.UserMessage("edit files", nil)
	u.ID = "u-files"
	appendEvent(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{u}}})
	appendEvent(undoStartEvent(t, h.session))
	start := h.session.Head()
	a := core.AssistantMessage("", "", []core.ToolCall{{ID: "call-write", Name: "Write", Input: `{"file_path":"edited.txt"}`}})
	a.ID = "a-files"
	appendEvent(session.Event{Source: &session.EventRef{Seq: start}, Payload: session.MessageAppendPayload{Messages: []ai.Message{a}}})
	tr := core.ToolResultMessage(core.ToolResult{ToolCallID: "call-write", ToolName: "Write", Content: ai.TextContent("ok")})
	tr.ID = "tr-files"
	appendEvent(session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{tr}}})

	h.rebuildTranscriptFromSession()
	h.Submit("/undo")
	h.Engine().RenderNow()
	if got, err := os.ReadFile(existing); err != nil || string(got) != "before\n" {
		t.Fatalf("edited.txt = %q, %v; want original content", got, err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("created.txt should be removed after undo, stat err=%v", err)
	}
	if flash := h.layout.Wait.Flash(); flash != "3 messages reverted" {
		t.Fatalf("flash = %q, want 3 messages reverted", flash)
	}
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Restored 2 files") {
		t.Fatalf("undo screen missing file restore notice:\n%s", screen)
	}
	snap := h.session.Snapshot()
	if active := snap.Messages(); len(active) != 0 {
		t.Fatalf("active messages = %+v, want none", active)
	}
}

func undoStartEvent(t *testing.T, s *session.Session) session.Event {
	t.Helper()
	digest, err := s.PutRequest(context.Background(), session.StandaloneRequest{
		System:   "test",
		Messages: []ai.Message{{ID: "input", Role: ai.RoleUser, Content: ai.TextContent("input")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider, model := "p", "m"
	return session.Event{Payload: session.InferenceStartPayload{
		Purpose: session.PurposeJudge,
		Request: session.EventConfig{Provider: &provider, Model: &model},
		Input:   session.InferenceInput{Standalone: digest},
	}}
}
