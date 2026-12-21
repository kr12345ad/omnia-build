package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseMode(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Mode
	}{
		{"", ModeOff},
		{"off", ModeOff},
		{"read-only", ModeReadOnly},
		{" READ_ONLY ", ModeReadOnly},
		{"workspace-write", ModeWorkspaceWrite},
		{"workspace", ModeWorkspaceWrite},
	} {
		got, err := ParseMode(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseMode(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := ParseMode("writable"); err == nil {
		t.Fatal("unknown mode must be rejected")
	}
	if got := ModeFromString("writable"); got != ModeOff {
		t.Fatalf("ModeFromString fallback = %q, want off", got)
	}
}

func TestProfileEnabled(t *testing.T) {
	for _, tc := range []struct {
		mode Mode
		want bool
	}{{ModeOff, false}, {"", false}, {ModeReadOnly, true}, {ModeWorkspaceWrite, true}, {"bogus", false}} {
		if got := (Profile{Mode: tc.mode}).Enabled(); got != tc.want {
			t.Errorf("Enabled(%q) = %v, want %v", tc.mode, got, tc.want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"a b", "'a b'"},
		{"it's", `'it'\''s'`},
		{"", "''"},
		{"$(rm -rf /)", "'$(rm -rf /)'"},
		{"a\nb", "'a\nb'"},
		{"--flag=value", "--flag=value"},
	} {
		if got := ShellQuote(tc.in); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	joined := ShellJoin([]string{"sandbox-exec", "-p", "a'b", "echo", "hi there"})
	if want := `sandbox-exec -p 'a'\''b' echo 'hi there'`; joined != want {
		t.Fatalf("ShellJoin = %q, want %q", joined, want)
	}
}

func TestWrapOffAndEmpty(t *testing.T) {
	if _, _, ok, reason := Wrap(Profile{}, "/tmp", []string{"echo"}); ok || reason != "sandbox mode is off" {
		t.Fatalf("off profile: ok=%v reason=%q", ok, reason)
	}
	if _, _, ok, reason := Wrap(Profile{Mode: ModeReadOnly}, "/tmp", nil); ok || !strings.Contains(reason, "empty") {
		t.Fatalf("empty argv: ok=%v reason=%q", ok, reason)
	}
}

func TestWrapWorkspaceWriteRequiresWorkspace(t *testing.T) {
	for _, ws := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		if _, _, ok, reason := Wrap(Profile{Mode: ModeWorkspaceWrite}, ws, []string{"echo"}); ok || !strings.Contains(reason, "workspace") {
			t.Fatalf("workspace %q: ok=%v reason=%q", ws, ok, reason)
		}
	}
}

func TestWrapWithFakeBackend(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no sandbox backend on this platform")
	}
	dir := t.TempDir()
	name := "sandbox-exec"
	if runtime.GOOS == "linux" {
		name = "bwrap"
	}
	fake := filepath.Join(dir, name)
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	profile := Profile{Mode: ModeWorkspaceWrite, Network: false}
	workspace := t.TempDir()
	wrapped, argv, ok, reason := Wrap(profile, workspace, []string{"bash", "-c", "echo hi"})
	if !ok {
		t.Fatalf("Wrap failed: %s", reason)
	}
	if argv[0] != fake {
		t.Fatalf("wrapper = %q, want fake backend %q", argv[0], fake)
	}
	if !strings.Contains(wrapped, fake) || !strings.Contains(wrapped, workspace) {
		t.Fatalf("wrapped command missing backend/workspace: %q", wrapped)
	}
	if Check(profile) != nil {
		t.Fatalf("Check = %v with fake backend", Check(profile))
	}

	t.Setenv("PATH", t.TempDir())
	if _, _, ok, reason := Wrap(profile, workspace, []string{"bash"}); ok || reason == "" {
		t.Fatalf("missing backend: ok=%v reason=%q", ok, reason)
	}
	if err := Check(profile); err == nil {
		t.Fatal("Check must fail without the backend")
	}
}

func TestProfileContext(t *testing.T) {
	if _, ok := ProfileFromContext(context.Background()); ok {
		t.Fatal("background context carries a profile")
	}
	want := Profile{Mode: ModeReadOnly, Network: true}
	got, ok := ProfileFromContext(WithProfile(context.Background(), want))
	if !ok || got != want {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
}
