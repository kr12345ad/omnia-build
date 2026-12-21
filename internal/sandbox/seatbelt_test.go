package sandbox

import (
	"strings"
	"testing"
)

func TestSeatbeltProfileModes(t *testing.T) {
	workspace := t.TempDir()

	readOnly := seatbeltProfile(Profile{Mode: ModeReadOnly, Network: true}, workspace)
	for _, want := range []string{"(version 1)", "(allow default)", "(deny file-write*)", "(allow file-write*"} {
		if !strings.Contains(readOnly, want) {
			t.Errorf("read-only profile missing %q:\n%s", want, readOnly)
		}
	}
	if strings.Contains(readOnly, workspace) {
		t.Errorf("read-only profile must not allow the workspace:\n%s", readOnly)
	}
	if strings.Contains(readOnly, "(deny network*)") {
		t.Errorf("network=true must not deny network:\n%s", readOnly)
	}

	write := seatbeltProfile(Profile{Mode: ModeWorkspaceWrite, Network: false}, workspace)
	if !strings.Contains(write, workspace) {
		t.Errorf("workspace-write profile missing workspace %q:\n%s", workspace, write)
	}
	if !strings.Contains(write, "(deny network*)") {
		t.Errorf("network=false must deny network:\n%s", write)
	}
}

func TestSeatbeltProfileEscaping(t *testing.T) {
	workspace := t.TempDir()
	weird := workspace + `/a"b\c`
	profile := seatbeltProfile(Profile{Mode: ModeWorkspaceWrite, Network: true}, weird)
	if !strings.Contains(profile, `a\"b\\c`) {
		t.Fatalf("workspace path was not escaped for SBPL:\n%s", profile)
	}
}

func TestSeatbeltProfileAllowsTemp(t *testing.T) {
	profile := seatbeltProfile(Profile{Mode: ModeReadOnly}, t.TempDir())
	for _, path := range canonicalPaths(tempPaths()) {
		if !strings.Contains(profile, sbplString(path)) {
			t.Errorf("temp path %q not allowed:\n%s", path, profile)
		}
	}
	if !strings.Contains(profile, sbplString("/dev/null")) {
		t.Error("/dev/null not allowed")
	}
}

func TestSeatbeltArgv(t *testing.T) {
	argv := seatbeltArgv("/usr/bin/sandbox-exec", Profile{Mode: ModeReadOnly, Network: true}, "/tmp/ws", []string{"bash", "-c", "echo hi"})
	if len(argv) != 6 || argv[0] != "/usr/bin/sandbox-exec" || argv[1] != "-p" {
		t.Fatalf("argv = %#v", argv)
	}
	if argv[3] != "bash" || argv[5] != "echo hi" {
		t.Fatalf("command not preserved: %#v", argv)
	}
}
