package session

import (
	"context"
	"testing"

	"github.com/genai-io/sdk-go/pkg/ai"
)

func undoStartEvent(t *testing.T, s *Session) Event {
	t.Helper()
	digest, err := s.PutRequest(context.Background(), StandaloneRequest{
		System:   "test",
		Messages: []ai.Message{{ID: "input", Role: ai.RoleUser, Content: ai.TextContent("input")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	provider, model := "p", "m"
	return Event{Payload: InferenceStartPayload{
		Purpose: PurposeJudge,
		Request: EventConfig{Provider: &provider, Model: &model},
		Input:   InferenceInput{Standalone: digest},
	}}
}

func TestTreeUndoTargetRevertsLastUserTurn(t *testing.T) {
	ctx := context.Background()
	store, err := openStoreIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, err := store.Create(ctx, CreateOptions{ID: "undo-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.Append(ctx, Event{Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u1", ai.RoleUser, "first")}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, undoStartEvent(t, s)); err != nil {
		t.Fatal(err)
	}
	start1 := s.Head()
	if err := s.Append(ctx, Event{Source: &EventRef{Seq: start1}, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("a1", ai.RoleAssistant, "one")}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, Event{Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u2", ai.RoleUser, "second")}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, undoStartEvent(t, s)); err != nil {
		t.Fatal(err)
	}
	start2 := s.Head()
	if err := s.Append(ctx, Event{Source: &EventRef{Seq: start2}, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("a2", ai.RoleAssistant, "two")}}}); err != nil {
		t.Fatal(err)
	}

	target, reverted, ok := s.Tree().UndoTarget()
	if !ok || reverted != 2 {
		t.Fatalf("UndoTarget = (%d, %d, %v), want last turn reverted with 2 messages", target, reverted, ok)
	}
	if err := s.SwitchBranch(ctx, target); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	active := snap.Messages()
	if len(active) != 2 || active[0].ID != "u1" || active[1].ID != "a1" {
		t.Fatalf("active after undo = %+v", active)
	}

	target, reverted, ok = s.Tree().UndoTarget()
	if !ok || reverted != 2 || target != 1 {
		t.Fatalf("second UndoTarget = (%d, %d, %v), want (1, 2, true)", target, reverted, ok)
	}
	if err := s.SwitchBranch(ctx, target); err != nil {
		t.Fatal(err)
	}
	snap = s.Snapshot()
	if active := snap.Messages(); len(active) != 0 {
		t.Fatalf("active after full undo = %+v", active)
	}
	if _, _, ok := s.Tree().UndoTarget(); ok {
		t.Fatal("UndoTarget should fail with no user prompt")
	}
}

func TestTreeUndoTargetAnchorsAcceptedInput(t *testing.T) {
	ctx := context.Background()
	store, err := openStoreIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, err := store.Create(ctx, CreateOptions{ID: "undo-2"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.Append(ctx, Event{Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u1", ai.RoleUser, "base")}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, Event{Payload: MessageAppendPayload{Messages: []ai.Message{eventText("uq", ai.RoleUser, "queued")}, Accepted: true}}); err != nil {
		t.Fatal(err)
	}
	accepted := s.Head()
	if err := s.Append(ctx, Event{Source: &EventRef{Seq: accepted}, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("uq", ai.RoleUser, "queued")}}}); err != nil {
		t.Fatal(err)
	}

	target, reverted, ok := s.Tree().UndoTarget()
	if !ok || reverted != 1 || target != accepted-1 {
		t.Fatalf("UndoTarget = (%d, %d, %v), want (%d, 1, true)", target, reverted, ok, accepted-1)
	}
	if err := s.SwitchBranch(ctx, target); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	active := snap.Messages()
	if len(active) != 1 || active[0].ID != "u1" {
		t.Fatalf("active after accepted-input undo = %+v", active)
	}
}
