package fs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/infra/proc"
	"github.com/genai-io/san/internal/sandbox"
)

// sandboxWrapper installs a fake sandbox backend on PATH that logs its argv
// and then execs the command it was asked to run. It returns the log path.
func sandboxWrapper(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no sandbox backend on this platform")
	}
	bash, ok := proc.BashPath()
	if !ok {
		t.Skip("no bash on this machine")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "wrapper.log")
	t.Setenv("SANDBOX_TEST_LOG", logPath)

	name, script := "sandbox-exec", "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SANDBOX_TEST_LOG\"\nshift 2\nexec \"$@\"\n"
	if runtime.GOOS == "linux" {
		name = "bwrap"
		script = "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SANDBOX_TEST_LOG\"\nwhile [ \"$#\" -gt 0 ] && [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bash, filepath.Join(dir, "bash")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return logPath
}

func readSandboxLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sandbox wrapper was not invoked: %v", err)
	}
	return string(data)
}

func assertSandboxLog(t *testing.T, logged string, profile sandbox.Profile, workspace string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		for _, want := range []string{"-p", "(deny file-write*)"} {
			if !strings.Contains(logged, want) {
				t.Errorf("seatbelt invocation missing %q: %s", want, logged)
			}
		}
		if profile.Mode == sandbox.ModeWorkspaceWrite && !strings.Contains(logged, workspace) {
			t.Errorf("seatbelt invocation missing workspace %q: %s", workspace, logged)
		}
		if !profile.Network && !strings.Contains(logged, "(deny network*)") {
			t.Errorf("seatbelt invocation missing network deny: %s", logged)
		}
		return
	}
	for _, want := range []string{"--ro-bind / /"} {
		if !strings.Contains(logged, want) {
			t.Errorf("bwrap invocation missing %q: %s", want, logged)
		}
	}
	if profile.Mode == sandbox.ModeWorkspaceWrite && !strings.Contains(logged, "--bind "+workspace) {
		t.Errorf("bwrap invocation missing workspace bind: %s", logged)
	}
	if !profile.Network && !strings.Contains(logged, "--unshare-net") {
		t.Errorf("bwrap invocation missing network unshare: %s", logged)
	}
}

func TestShellToolWrapsLocalCommandInSandbox(t *testing.T) {
	logPath := sandboxWrapper(t)
	workspace := t.TempDir()
	profile := sandbox.Profile{Mode: sandbox.ModeWorkspaceWrite, Network: false}
	ctx := sandbox.WithProfile(context.Background(), profile)

	res := bashTool(t).ExecuteApproved(ctx, map[string]any{"command": "echo sandboxed"}, workspace)
	if !res.Success || !strings.Contains(res.Output, "sandboxed") {
		t.Fatalf("sandboxed command failed: %+v", res)
	}
	assertSandboxLog(t, readSandboxLog(t, logPath), profile, workspace)
}

func TestShellToolSandboxesLegacyPath(t *testing.T) {
	logPath := sandboxWrapper(t)
	workspace := t.TempDir()
	profile := sandbox.Profile{Mode: sandbox.ModeReadOnly, Network: true}
	ctx := sandbox.WithProfile(context.Background(), profile)

	// A compound command is not eligible for the persistent shell engine, so
	// it exercises the per-command legacy path.
	res := bashTool(t).ExecuteApproved(ctx, map[string]any{"command": "echo one; echo two"}, workspace)
	if !res.Success || !strings.Contains(res.Output, "one") || !strings.Contains(res.Output, "two") {
		t.Fatalf("legacy sandboxed command failed: %+v", res)
	}
	assertSandboxLog(t, readSandboxLog(t, logPath), profile, workspace)
}

func TestShellToolRefusesUnavailableSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no sandbox backend on this platform")
	}
	bash, ok := proc.BashPath()
	if !ok {
		t.Skip("no bash on this machine")
	}
	dir := t.TempDir()
	if err := os.Symlink(bash, filepath.Join(dir, "bash")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	ctx := sandbox.WithProfile(context.Background(), sandbox.Profile{Mode: sandbox.ModeReadOnly, Network: true})
	res := bashTool(t).ExecuteApproved(ctx, map[string]any{"command": "echo nope"}, t.TempDir())
	if res.Success {
		t.Fatalf("command ran despite unavailable sandbox: %+v", res)
	}
	if !strings.Contains(res.Error, "sandbox") || !strings.Contains(res.Error, "unavailable") {
		t.Fatalf("error = %q, want a clear sandbox-unavailable message", res.Error)
	}
}
