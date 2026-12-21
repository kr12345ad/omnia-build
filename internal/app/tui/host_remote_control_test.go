package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/remote"
	"github.com/genai-io/san/internal/runtime"
	"github.com/genai-io/san/internal/tool/perm"
	"github.com/genai-io/tui-go/term"
)

// fakeRemoteControl implements remote.ControlPeer for TUI bridge tests.
type fakeRemoteControl struct {
	mu        sync.Mutex
	sent      int
	requests  []remote.PermissionRequest
	responses []remote.PermissionResponse
	resolved  []remote.PermissionResolved
	turns     []remote.TurnStatus
	prompts   []string
}

func newFakeRemoteControl() *fakeRemoteControl {
	return &fakeRemoteControl{sent: 1}
}

func (f *fakeRemoteControl) BroadcastPermissionRequest(req remote.PermissionRequest) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return f.sent
}

func (f *fakeRemoteControl) BroadcastPermissionResponse(resp remote.PermissionResponse) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, resp)
	return f.sent
}

func (f *fakeRemoteControl) BroadcastPermissionResolved(res remote.PermissionResolved) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved = append(f.resolved, res)
	return f.sent
}

func (f *fakeRemoteControl) BroadcastTurnStatus(status remote.TurnStatus) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns = append(f.turns, status)
	return f.sent
}

func (f *fakeRemoteControl) SendPromptSubmit(text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prompts = append(f.prompts, text)
	return "testbox", nil
}

func (f *fakeRemoteControl) snapshot() ([]remote.PermissionRequest, []remote.PermissionResponse, []remote.PermissionResolved, []remote.TurnStatus, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remote.PermissionRequest(nil), f.requests...),
		append([]remote.PermissionResponse(nil), f.responses...),
		append([]remote.PermissionResolved(nil), f.resolved...),
		append([]remote.TurnStatus(nil), f.turns...),
		append([]string(nil), f.prompts...)
}

func newRemoteApprovalRequest(t *testing.T) (*runtime.PermGateRequest, chan runtime.PermGateResponse) {
	t.Helper()
	reply := make(chan runtime.PermGateResponse, 1)
	return &runtime.PermGateRequest{
		Context:    context.Background(),
		RequestID:  "req-remote-1",
		ToolCallID: "call-remote-1",
		ToolName:   "Bash",
		Input:      map[string]any{"command": "go test ./..."},
		Response:   reply,
	}, reply
}

func TestRemoteApprovalBroadcastAndApprove(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}
	req, reply := newRemoteApprovalRequest(t)

	h.showApprovalNow(req)

	requests, _, _, _, _ := fake.snapshot()
	if len(requests) != 1 {
		t.Fatalf("broadcast requests = %+v, want 1", requests)
	}
	got := requests[0]
	if got.ID == "" || got.Tool != "Bash" || got.Expires == 0 {
		t.Fatalf("permission request = %+v", got)
	}
	if !strings.Contains(got.Summary, "go test ./...") || got.Args["command"] != "go test ./..." {
		t.Fatalf("permission preview = summary %q args %+v", got.Summary, got.Args)
	}

	h.resolveRemotePermission(remote.PermissionResponse{ID: got.ID, Decision: remote.PermissionAllow})
	select {
	case resp := <-reply:
		if !resp.Allow || resp.Scope != "once" {
			t.Fatalf("remote allow response = %+v, want allow once", resp)
		}
	default:
		t.Fatal("remote allow did not resolve the pending prompt")
	}
	_, _, resolved, _, _ := fake.snapshot()
	if len(resolved) != 1 || resolved[0].ID != got.ID || resolved[0].Decision != remote.PermissionResolvedAllowed {
		t.Fatalf("resolved broadcasts = %+v", resolved)
	}
	if len(h.remotePerms) != 0 {
		t.Fatalf("pending remote permissions after resolve = %+v", h.remotePerms)
	}
}

func TestRemoteApprovalDenyAndStaleID(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}
	req, reply := newRemoteApprovalRequest(t)
	h.showApprovalNow(req)
	requests, _, _, _, _ := fake.snapshot()
	id := requests[0].ID

	// Unknown IDs never resolve anything.
	h.resolveRemotePermission(remote.PermissionResponse{ID: "perm-unknown", Decision: remote.PermissionAllow})
	select {
	case resp := <-reply:
		t.Fatalf("stale ID resolved the prompt: %+v", resp)
	default:
	}
	if _, _, resolved, _, _ := fake.snapshot(); len(resolved) != 0 {
		t.Fatalf("stale ID broadcast a resolution: %+v", resolved)
	}

	h.resolveRemotePermission(remote.PermissionResponse{ID: id, Decision: remote.PermissionDeny})
	select {
	case resp := <-reply:
		if resp.Allow {
			t.Fatalf("remote deny response = %+v, want deny", resp)
		}
	default:
		t.Fatal("remote deny did not resolve the pending prompt")
	}
	// A second answer for the same ID is ignored.
	h.resolveRemotePermission(remote.PermissionResponse{ID: id, Decision: remote.PermissionAllow})
	select {
	case resp := <-reply:
		t.Fatalf("duplicate answer delivered: %+v", resp)
	default:
	}
}

func TestRemoteApprovalExpiredAnswerIgnored(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}
	req, reply := newRemoteApprovalRequest(t)
	h.showApprovalNow(req)
	requests, _, _, _, _ := fake.snapshot()
	id := requests[0].ID

	h.remotePerms[id].expires = h.remotePerms[id].expires.Add(-time.Hour)
	h.resolveRemotePermission(remote.PermissionResponse{ID: id, Decision: remote.PermissionAllow})
	select {
	case resp := <-reply:
		t.Fatalf("expired answer resolved the prompt: %+v", resp)
	default:
	}
	_, _, resolved, _, _ := fake.snapshot()
	if len(resolved) != 1 || resolved[0].Decision != remote.PermissionResolvedWithdrawn {
		t.Fatalf("expired answer resolutions = %+v", resolved)
	}
}

func TestRemoteApprovalLocalKeyPressBroadcastsResolution(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}
	req, reply := newRemoteApprovalRequest(t)
	h.showApprovalNow(req)

	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'y'})
	select {
	case resp := <-reply:
		if !resp.Allow || resp.Scope != "once" {
			t.Fatalf("local allow response = %+v", resp)
		}
	default:
		t.Fatal("local key press did not resolve the prompt")
	}
	_, _, resolved, _, _ := fake.snapshot()
	if len(resolved) != 1 || resolved[0].Decision != remote.PermissionResolvedAllowed {
		t.Fatalf("local resolution broadcasts = %+v", resolved)
	}
}

func TestRemoteApprovalChoiceMapping(t *testing.T) {
	once := &perm.PermissionRequest{OnceOnly: true}
	open := &perm.PermissionRequest{}
	if got := remoteApprovalChoice(open, remote.PermissionResponse{Decision: remote.PermissionAllow, Note: remote.PermissionNoteSession}); got != overlay.ApprovalAllowAlways {
		t.Fatalf("session allow on open prompt = %v, want AllowAlways", got)
	}
	if got := remoteApprovalChoice(once, remote.PermissionResponse{Decision: remote.PermissionAllow, Note: remote.PermissionNoteSession}); got != overlay.ApprovalAllowOnce {
		t.Fatalf("session allow on once-only prompt = %v, want AllowOnce", got)
	}
	if got := remoteApprovalChoice(open, remote.PermissionResponse{Decision: remote.PermissionDeny}); got != overlay.ApprovalReject {
		t.Fatalf("deny = %v, want Reject", got)
	}
}

func TestRemotePromptSubmitQueuesWhileStreaming(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	h.streaming = true
	h.submitRemotePrompt("  follow up  ")
	if len(h.pendingQueue) != 1 || h.pendingQueue[0] != "follow up" {
		t.Fatalf("pendingQueue = %+v, want the remote follow-up", h.pendingQueue)
	}
}

func TestRemotePromptSubmitIdleUsesNormalInput(t *testing.T) {
	h, ht := newTestHost(t, 120, 40)
	h.provider = nil
	h.currentModel = nil
	h.submitRemotePrompt("hello from remote")
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "No model configured") {
		t.Fatalf("idle remote prompt did not go through Submit:\n%s", screen)
	}
	if len(h.pendingQueue) != 0 {
		t.Fatalf("idle remote prompt was queued: %+v", h.pendingQueue)
	}
}

func TestRemoteTurnStatusBroadcast(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}
	h.broadcastRemoteTurnStatus(remote.TurnRunning, "working")
	h.broadcastRemoteTurnStatus(remote.TurnDone, "")
	_, _, _, turns, _ := fake.snapshot()
	if len(turns) != 2 || turns[0].State != remote.TurnRunning || turns[0].Summary != "working" || turns[1].State != remote.TurnDone {
		t.Fatalf("turn status broadcasts = %+v", turns)
	}
}

func TestFinishStreamingBroadcastsTurnStatus(t *testing.T) {
	h, _ := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}

	h.streaming = true
	h.finishStreaming(nil, core.Result{}, false)
	_, _, _, turns, _ := fake.snapshot()
	if len(turns) != 1 || turns[0].State != remote.TurnDone {
		t.Fatalf("completed turn broadcasts = %+v", turns)
	}

	h.streaming = true
	h.finishStreaming(errors.New("boom"), core.Result{StopReason: core.StopError}, false)
	_, _, _, turns, _ = fake.snapshot()
	if len(turns) != 2 || turns[1].State != remote.TurnFailed || !strings.Contains(turns[1].Summary, "boom") {
		t.Fatalf("failed turn broadcasts = %+v", turns)
	}

	// A second finish without a running turn does not duplicate status.
	h.finishStreaming(nil, core.Result{}, false)
	if _, _, _, turns, _ = fake.snapshot(); len(turns) != 2 {
		t.Fatalf("idle finish broadcast = %+v", turns)
	}
}

func TestRemotePermissionRequestShowsApprovalAndAnswers(t *testing.T) {
	h, ht := newTestHost(t, 120, 40)
	fake := newFakeRemoteControl()
	h.remoteControlOverride = []remote.ControlPeer{fake}

	h.presentRemotePermission(remote.PermissionRequest{
		ID:      "perm-in",
		Tool:    "Bash",
		Summary: "go test ./...",
		Args:    map[string]any{"command": "go test ./..."},
	})
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Allow Bash?") || !strings.Contains(screen, "go test ./...") {
		t.Fatalf("remote approval not rendered:\n%s", screen)
	}

	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'y'})
	_, responses, _, _, _ := fake.snapshot()
	if len(responses) != 1 || responses[0].ID != "perm-in" || responses[0].Decision != remote.PermissionAllow {
		t.Fatalf("remote approval responses = %+v", responses)
	}
	if len(h.remoteApprovalPrompts) != 0 {
		t.Fatalf("remote approval still tracked: %+v", h.remoteApprovalPrompts)
	}
}

func TestRemotePermissionResolvedDismissesApproval(t *testing.T) {
	h, ht := newTestHost(t, 120, 40)
	h.presentRemotePermission(remote.PermissionRequest{ID: "perm-in-2", Tool: "Edit", Summary: "edit notes.txt"})
	h.Engine().RenderNow()
	if !strings.Contains(strings.Join(ht.ScreenLines(), "\n"), "Allow Edit?") {
		t.Fatalf("remote approval not rendered:\n%s", strings.Join(ht.ScreenLines(), "\n"))
	}
	h.dismissRemotePermission(remote.PermissionResolved{ID: "perm-in-2", Decision: remote.PermissionResolvedWithdrawn})
	h.Engine().RenderNow()
	if strings.Contains(strings.Join(ht.ScreenLines(), "\n"), "Allow Edit?") {
		t.Fatalf("remote approval still rendered after resolution:\n%s", strings.Join(ht.ScreenLines(), "\n"))
	}
	if len(h.remoteApprovalPrompts) != 0 {
		t.Fatalf("remote approval still tracked: %+v", h.remoteApprovalPrompts)
	}
}
