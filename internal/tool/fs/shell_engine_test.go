package fs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSimpleCommandUsesWiredShellEngine(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := bashTool(t).ExecuteApproved(context.Background(), map[string]any{"command": "ls hello.txt"}, dir)
	if !res.Success || !strings.Contains(res.Output, "hello.txt") {
		t.Fatalf("ls via shell engine failed: %+v", res)
	}
	shellEngineMu.Lock()
	found := false
	for key := range shellEnginePools {
		if strings.Contains(key, dir) {
			found = true
			break
		}
	}
	shellEngineMu.Unlock()
	if !found {
		t.Fatalf("simple command did not create a shell engine pool for %s", dir)
	}
}

func TestShellEngineEligibility(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"ls -la", true},
		{"echo hi", true},
		{"printf 'a\\nb'", false},
		{"echo hi; rm -rf x", false},
		{"cat file | grep x", false},
		{"echo $HOME", false},
		{"cd subdir", false},
		{"seq 1 10", false},
	} {
		if got := isSimpleShellCommand(tc.command); got != tc.want {
			t.Errorf("isSimpleShellCommand(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}
