package sandbox

import (
	"slices"
	"strings"
	"testing"
)

func TestBwrapArgvReadOnly(t *testing.T) {
	argv := bwrapArgv("/usr/bin/bwrap", Profile{Mode: ModeReadOnly, Network: false}, "/home/u/ws", "/tmp", []string{"bash", "-c", "echo hi"})
	joined := strings.Join(argv, " ")
	for _, want := range []string{"--ro-bind / /", "--dev /dev", "--proc /proc", "--tmpfs /tmp", "--unshare-net", "--die-with-parent", "-- bash -c"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", want, joined)
		}
	}
	if strings.Contains(joined, "--bind /home/u/ws") {
		t.Errorf("read-only must not bind the workspace writable: %q", joined)
	}
	if !strings.Contains(joined, "--ro-bind /home/u/ws /home/u/ws") {
		t.Errorf("read-only workspace not re-exposed: %q", joined)
	}
	if !slices.Equal(argv[len(argv)-3:], []string{"bash", "-c", "echo hi"}) {
		t.Fatalf("command not appended: %#v", argv)
	}
}

func TestBwrapArgvWorkspaceWrite(t *testing.T) {
	argv := bwrapArgv("bwrap", Profile{Mode: ModeWorkspaceWrite, Network: true}, "/home/u/ws", "/tmp", []string{"sh"})
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--bind /home/u/ws /home/u/ws") {
		t.Errorf("workspace not bound writable: %q", joined)
	}
	if strings.Contains(joined, "--unshare-net") {
		t.Errorf("network=true must keep the network: %q", joined)
	}
}

func TestBwrapArgvBindsOutsideTmp(t *testing.T) {
	argv := bwrapArgv("bwrap", Profile{Mode: ModeReadOnly}, "/ws", "/var/tmp/scratch", []string{"sh"})
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--bind /var/tmp/scratch /var/tmp/scratch") {
		t.Errorf("temp dir outside /tmp not bound: %q", joined)
	}
	inside := strings.Join(bwrapArgv("bwrap", Profile{Mode: ModeReadOnly}, "/ws", "/tmp/x", []string{"sh"}), " ")
	if strings.Contains(inside, "--bind /tmp/x /tmp/x") {
		t.Errorf("temp dir inside /tmp should rely on the tmpfs: %q", inside)
	}
}

func TestPathWithin(t *testing.T) {
	for _, tc := range []struct {
		path, root string
		want       bool
	}{
		{"/tmp", "/tmp", true},
		{"/tmp/a/b", "/tmp", true},
		{"/tmpfoo", "/tmp", false},
		{"/var/tmp", "/tmp", false},
	} {
		if got := pathWithin(tc.path, tc.root); got != tc.want {
			t.Errorf("pathWithin(%q, %q) = %v, want %v", tc.path, tc.root, got, tc.want)
		}
	}
}
