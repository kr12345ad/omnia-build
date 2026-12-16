package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTrackerCaptureRecordRollback(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "repo")
	storeDir := filepath.Join(root, "snapshots")
	writeFile(t, filepath.Join(workspace, "a.txt"), "one\n", 0o644)
	writeFile(t, filepath.Join(workspace, "nested", "keep.txt"), "keep\n", 0o644)
	writeFile(t, filepath.Join(workspace, ".gitignore"), "ignored.txt\n", 0o644)
	writeFile(t, filepath.Join(workspace, "ignored.txt"), "ignored\n", 0o644)

	tracker := NewTracker(storeDir, workspace)

	before1, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(workspace, "a.txt"), "two\n", 0o644)
	writeFile(t, filepath.Join(workspace, "nested", "new.txt"), "new\n", 0o755)
	if err := os.Remove(filepath.Join(workspace, "nested", "keep.txt")); err != nil {
		t.Fatal(err)
	}
	// Ignored files are intentionally outside snapshot tracking.
	writeFile(t, filepath.Join(workspace, "ignored.txt"), "changed-ignored\n", 0o644)
	after1, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.Record("call-1", before1, after1); err != nil {
		t.Fatal(err)
	}

	// A second edit to the same file, with its own before/after pair.
	before2, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(workspace, "a.txt"), "three\n", 0o644)
	after2, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.Record("call-2", before2, after2); err != nil {
		t.Fatal(err)
	}

	// Restoring newest first must return the file to the original content.
	result, err := tracker.Rollback([]string{"call-2", "call-1"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Calls != 2 {
		t.Fatalf("calls = %d, want 2", result.Calls)
	}
	for _, rel := range []string{"a.txt", "nested/keep.txt", "nested/new.txt"} {
		if !slices.Contains(result.Restored, rel) {
			t.Fatalf("restored = %v, missing %s", result.Restored, rel)
		}
	}
	if got := readFile(t, filepath.Join(workspace, "a.txt")); got != "one\n" {
		t.Fatalf("a.txt = %q, want original", got)
	}
	if got := readFile(t, filepath.Join(workspace, "nested", "keep.txt")); got != "keep\n" {
		t.Fatalf("keep.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "nested", "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt should have been removed, stat err = %v", err)
	}
	if got := readFile(t, filepath.Join(workspace, "ignored.txt")); got != "changed-ignored\n" {
		t.Fatalf("ignored.txt = %q, should stay untracked", got)
	}

	// Rollback is idempotent for already-removed files and missing calls skip.
	result, err = tracker.Rollback([]string{"does-not-exist"})
	if err != nil || result.Calls != 0 || len(result.Restored) != 0 {
		t.Fatalf("missing rollback = %+v, %v", result, err)
	}

	// Redo restores calls oldest first so the latest after-state wins.
	redo, err := tracker.Redo([]string{"call-1", "call-2"})
	if err != nil {
		t.Fatal(err)
	}
	if redo.Calls != 2 {
		t.Fatalf("redo calls = %d, want 2", redo.Calls)
	}
	if got := readFile(t, filepath.Join(workspace, "a.txt")); got != "three\n" {
		t.Fatalf("a.txt after redo = %q, want three", got)
	}
	if got := readFile(t, filepath.Join(workspace, "nested", "new.txt")); got != "new\n" {
		t.Fatalf("new.txt after redo = %q", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "nested", "keep.txt")); !os.IsNotExist(err) {
		t.Fatalf("keep.txt should be deleted again after redo, stat err=%v", err)
	}
}

func TestTrackerRecordsNothingForUnchangedCall(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "repo")
	writeFile(t, filepath.Join(workspace, "a.txt"), "one\n", 0o644)
	tracker := NewTracker(filepath.Join(root, "snapshots"), workspace)
	before, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	after, err := tracker.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.Record("call", before, after); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tracker.entryPath("call")); !os.IsNotExist(err) {
		t.Fatalf("unchanged call should not write an entry, err=%v", err)
	}
}

func TestWrapToolSnapshotsAndRollsBackMutation(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "repo")
	writeFile(t, filepath.Join(workspace, "a.txt"), "before\n", 0o644)
	tracker := NewTracker(filepath.Join(root, "snapshots"), workspace)
	inner := sdkagent.ToolFunc("Bash", "mutate workspace", func(context.Context, struct{}) (sdkagent.Result, error) {
		writeFile(t, filepath.Join(workspace, "a.txt"), "after\n", 0o644)
		writeFile(t, filepath.Join(workspace, "created.txt"), "created\n", 0o644)
		return sdkagent.TextResult("ok"), nil
	})
	wrapped := WrapTool(inner, tracker)
	if _, err := wrapped.Run(context.Background(), ai.ToolCall{ID: "call-1", Name: "Bash", Input: "{}"}); err != nil {
		t.Fatal(err)
	}
	result, err := tracker.Rollback([]string{"call-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Restored) != 2 {
		t.Fatalf("restored = %v, want two paths", result.Restored)
	}
	if got := readFile(t, filepath.Join(workspace, "a.txt")); got != "before\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("created.txt should be removed: %v", err)
	}
}
