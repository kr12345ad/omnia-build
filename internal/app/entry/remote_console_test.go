package entry

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/remote"
)

type fakeServeSender struct {
	responses []remote.PermissionResponse
	prompts   []string
	peers     int
	promptErr error
}

func (f *fakeServeSender) BroadcastPermissionResponse(resp remote.PermissionResponse) int {
	f.responses = append(f.responses, resp)
	return f.peers
}

func (f *fakeServeSender) SendPromptSubmit(text string) (string, error) {
	f.prompts = append(f.prompts, text)
	if f.promptErr != nil {
		return "", f.promptErr
	}
	return "testbox", nil
}

func TestParseServeInput(t *testing.T) {
	two := []servePendingPermission{{ID: "perm-1"}, {ID: "perm-2"}}
	cases := []struct {
		name    string
		line    string
		pending []servePendingPermission
		want    serveInputAction
	}{
		{name: "empty", line: "  "},
		{name: "prompt", line: "run the tests again", want: serveInputAction{Kind: serveInputPrompt, Text: "run the tests again"}},
		{name: "allow oldest", line: "y", pending: two, want: serveInputAction{Kind: serveInputPermission, Target: "perm-1", Decision: remote.PermissionAllow}},
		{name: "deny by index", line: "n 2", pending: two, want: serveInputAction{Kind: serveInputPermission, Target: "perm-2", Decision: remote.PermissionDeny}},
		{name: "always by id", line: "a perm-1", pending: two, want: serveInputAction{Kind: serveInputPermission, Target: "perm-1", Decision: remote.PermissionAllow, Always: true}},
		{name: "allow by unique prefix", line: "yes 2", pending: two, want: serveInputAction{Kind: serveInputPermission, Target: "perm-2", Decision: remote.PermissionAllow}},
		{name: "ambiguous prefix stays a prompt", line: "y perm", pending: two, want: serveInputAction{Kind: serveInputPrompt, Text: "y perm"}},
		{name: "unknown index stays a prompt", line: "n 9", pending: two, want: serveInputAction{Kind: serveInputPrompt, Text: "n 9"}},
		{name: "decision without pending", line: "y"},
		{name: "sentence starting with a", line: "a quick question", pending: two, want: serveInputAction{Kind: serveInputPrompt, Text: "a quick question"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseServeInput(tc.line, tc.pending); got != tc.want {
				t.Fatalf("parseServeInput(%q) = %+v, want %+v", tc.line, got, tc.want)
			}
		})
	}
}

func TestServeConsoleAnswersAndForwards(t *testing.T) {
	var out bytes.Buffer
	sender := &fakeServeSender{peers: 1}
	console := newServeConsole(&out, sender)

	console.permissionRequested(remote.PermissionRequest{
		ID: "perm-1", Tool: "Bash", Summary: "go test ./...", Args: map[string]any{"command": "go test ./..."},
	})
	console.permissionRequested(remote.PermissionRequest{
		ID: "perm-2", Tool: "Write", Args: map[string]any{"file_path": "notes.txt", "content": "(120 bytes)"},
	})
	if !strings.Contains(out.String(), "perm-1") || !strings.Contains(out.String(), "perm-2") || !strings.Contains(out.String(), "Bash") {
		t.Fatalf("pending approvals not printed:\n%s", out.String())
	}

	console.handleLine("y 2")
	console.handleLine("a")
	console.handleLine("please summarize the diff")
	if len(sender.responses) != 2 {
		t.Fatalf("responses = %+v, want 2", sender.responses)
	}
	if sender.responses[0] != (remote.PermissionResponse{ID: "perm-2", Decision: remote.PermissionAllow}) {
		t.Fatalf("first response = %+v", sender.responses[0])
	}
	if sender.responses[1] != (remote.PermissionResponse{ID: "perm-1", Decision: remote.PermissionAllow, Note: remote.PermissionNoteSession}) {
		t.Fatalf("second response = %+v", sender.responses[1])
	}
	if len(sender.prompts) != 1 || sender.prompts[0] != "please summarize the diff" {
		t.Fatalf("prompts = %+v", sender.prompts)
	}

	// A withdrawal from the agent clears a pending approval and prints it.
	console.permissionRequested(remote.PermissionRequest{ID: "perm-3", Tool: "Edit"})
	console.permissionResolved(remote.PermissionResolved{ID: "perm-3", Decision: remote.PermissionResolvedWithdrawn})
	console.handleLine("n 1")
	if len(sender.responses) != 2 {
		t.Fatalf("response sent for a cleared approval: %+v", sender.responses)
	}

	// No paired computer: the answer is reported, not silently dropped.
	noPeer := &fakeServeSender{}
	quiet := newServeConsole(&out, noPeer)
	quiet.permissionRequested(remote.PermissionRequest{ID: "perm-9", Tool: "Bash"})
	quiet.handleLine("y")
	if len(noPeer.responses) != 1 {
		t.Fatalf("response not attempted without peers: %+v", noPeer.responses)
	}
}

func TestServeConsolePrunesExpiredApprovals(t *testing.T) {
	var out bytes.Buffer
	sender := &fakeServeSender{peers: 1}
	console := newServeConsole(&out, sender)
	now := time.UnixMilli(1_700_000_000_000)
	console.now = func() time.Time { return now }

	console.permissionRequested(remote.PermissionRequest{ID: "perm-old", Tool: "Bash", Expires: now.Add(-time.Second).UnixMilli()})
	console.permissionRequested(remote.PermissionRequest{ID: "perm-new", Tool: "Read", Expires: now.Add(time.Minute).UnixMilli()})
	console.handleLine("y")
	if len(sender.responses) != 1 || sender.responses[0].ID != "perm-new" {
		t.Fatalf("responses = %+v, want the unexpired approval", sender.responses)
	}
	if !strings.Contains(out.String(), "expired") {
		t.Fatalf("expiry not reported:\n%s", out.String())
	}
}

func TestServeConsoleTurnStatus(t *testing.T) {
	var out bytes.Buffer
	console := newServeConsole(&out, nil)
	console.turnStatus(remote.TurnStatus{State: remote.TurnRunning, Summary: "working"})
	console.turnStatus(remote.TurnStatus{State: remote.TurnDone, Summary: "tests passed"})
	console.turnStatus(remote.TurnStatus{State: remote.TurnFailed, Summary: "build failed"})
	text := out.String()
	for _, want := range []string{"Turn running: working", "Turn done: tests passed", "Turn failed: build failed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("turn output missing %q:\n%s", want, text)
		}
	}
}
