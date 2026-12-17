package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestResumeRestoresStateAndReportsInterruptedTurn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 100, 34)
	ctx := context.Background()
	if err := h.session.Save(ctx); err != nil {
		t.Fatal(err)
	}
	user := core.UserMessage("resume me", nil)
	user.ID = "u-resume"
	if err := h.session.Append(ctx, session.Event{Payload: session.MessageAppendPayload{Messages: []ai.Message{user}}}); err != nil {
		t.Fatal(err)
	}
	if err := h.session.Append(ctx, undoStartEvent(t, h.session)); err != nil {
		t.Fatal(err)
	}
	start := h.session.Head()
	if err := h.session.Append(ctx, session.Event{
		Source:  &session.EventRef{Seq: start},
		Payload: session.InferenceFinishPayload{Outcome: session.OutcomeCancelled, StopReason: "aborted", Reason: "context canceled"},
	}); err != nil {
		t.Fatal(err)
	}
	id := h.session.ID()
	if err := h.resumeSessionByID(ctx, id); err != nil {
		t.Fatal(err)
	}
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"resume me", "previous turn was interrupted before a response was committed"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("resumed screen missing %q:\n%s", want, screen)
		}
	}
	snap := h.session.Snapshot()
	if snap.State().Title == nil || *snap.State().Title != "resume me" {
		t.Fatalf("resumed session did not backfill title: %+v", snap.State().Title)
	}
	if snap.Config().Mode == nil {
		t.Fatalf("resumed session did not backfill mode config: %+v", snap.Config())
	}
}
