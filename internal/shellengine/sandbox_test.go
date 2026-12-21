package shellengine

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/sandbox"
)

func TestSessionWrapsShellWithSandbox(t *testing.T) {
	original := wrapSandboxArgv
	t.Cleanup(func() { wrapSandboxArgv = original })

	var gotProfile sandbox.Profile
	var gotWorkspace string
	var gotArgv []string
	wrapSandboxArgv = func(profile sandbox.Profile, workspace string, argv []string) (string, []string, bool, string) {
		gotProfile, gotWorkspace, gotArgv = profile, workspace, append([]string(nil), argv...)
		// A passthrough stub keeps the session protocol working while making
		// the wrapped argv observable.
		wrapped := append([]string{"sh", "-c", `exec "$@"`, "sandbox"}, argv...)
		return "", wrapped, true, ""
	}

	workspace := t.TempDir()
	profile := sandbox.Profile{Mode: sandbox.ModeReadOnly, Network: false}
	sess := newTestSession(t, Config{Sandbox: profile, Workspace: workspace})
	res := runOK(t, sess, "echo sandboxed")
	if strings.TrimSpace(res.Stdout) != "sandboxed" {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	if gotProfile != profile || gotWorkspace != workspace {
		t.Fatalf("wrapped with profile=%+v workspace=%q, want %+v %q", gotProfile, gotWorkspace, profile, workspace)
	}
	if len(gotArgv) == 0 || gotArgv[0] == "" {
		t.Fatalf("shell argv not preserved: %#v", gotArgv)
	}
}

func TestSessionSandboxUnavailableFails(t *testing.T) {
	original := wrapSandboxArgv
	t.Cleanup(func() { wrapSandboxArgv = original })
	wrapSandboxArgv = func(sandbox.Profile, string, []string) (string, []string, bool, string) {
		return "", nil, false, "test backend missing"
	}
	_, err := NewSession(Config{Dir: t.TempDir(), Sandbox: sandbox.Profile{Mode: sandbox.ModeReadOnly, Network: true}})
	if err == nil || !strings.Contains(err.Error(), "sandbox unavailable") || !strings.Contains(err.Error(), "test backend missing") {
		t.Fatalf("NewSession error = %v, want sandbox unavailable", err)
	}
}

// TestSessionRealSandboxDeniesNetwork exercises the host's actual sandbox
// backend against a local listener when it is available; elsewhere it skips.
func TestSessionRealSandboxDeniesNetwork(t *testing.T) {
	profile := sandbox.Profile{Mode: sandbox.ModeReadOnly, Network: false}
	if err := sandbox.Check(profile); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	sess := newTestSession(t, Config{
		Shell:     bash,
		Dir:       t.TempDir(),
		Sandbox:   profile,
		Workspace: t.TempDir(),
	})
	res := runOK(t, sess, fmt.Sprintf("(exec 3<>/dev/tcp/127.0.0.1/%d) 2>/dev/null && echo connected || echo blocked", port))
	if !strings.Contains(res.Stdout, "blocked") {
		t.Fatalf("network was reachable inside a network-denied sandbox: %+v", res)
	}
}

// TestSessionRealSandboxWorkspaceWrite verifies the workspace bind is usable.
func TestSessionRealSandboxWorkspaceWrite(t *testing.T) {
	workspace := t.TempDir()
	profile := sandbox.Profile{Mode: sandbox.ModeWorkspaceWrite, Network: true}
	if err := sandbox.Check(profile); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	sess := newTestSession(t, Config{Dir: workspace, Sandbox: profile, Workspace: workspace})
	runOK(t, sess, "echo ok > allowed.txt")
	if data, err := os.ReadFile(filepath.Join(workspace, "allowed.txt")); err != nil || strings.TrimSpace(string(data)) != "ok" {
		t.Fatalf("workspace-write did not allow the write: %q, %v", data, err)
	}
}
