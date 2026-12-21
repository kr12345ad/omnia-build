package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func manager(t *testing.T, dir string) *Manager {
	t.Helper()
	m, err := NewManager(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCreateListAndRemove(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	m := manager(t, dir)

	wt, err := m.Create(ctx, "team-1")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if wt.Name != "team-1" || wt.Branch != "omnia/team/team-1" {
		t.Fatalf("worktree = %+v", wt)
	}
	if !strings.HasPrefix(wt.Path, m.Root()) {
		t.Fatalf("path %q not under %q", wt.Path, m.Root())
	}
	if _, err := m.Create(ctx, "team-1"); err == nil {
		t.Fatal("creating the same worktree twice should fail")
	}

	list, err := m.List(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "team-1" {
		t.Fatalf("List = %+v, %v", list, err)
	}

	if err := m.Remove(ctx, "team-1", false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if list, err := m.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("after Remove: %+v, %v", list, err)
	}
	if out := gitRun(t, dir, "branch", "--list", "omnia/team/*"); strings.TrimSpace(out) != "" {
		t.Fatalf("branch survived removal: %s", out)
	}
}

func TestDiffAndMerge(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	m := manager(t, dir)
	wt, err := m.Create(ctx, "winner")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "new.txt"), []byte("fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	diff, err := m.Diff(ctx, "winner")
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !strings.Contains(diff, "-one") || !strings.Contains(diff, "+two") || !strings.Contains(diff, "+fresh") {
		t.Fatalf("diff = %s", diff)
	}
	stat, err := m.DiffStat(ctx, "winner")
	if err != nil || !strings.Contains(stat, "a.txt") || !strings.Contains(stat, "new.txt (new)") {
		t.Fatalf("stat = %q, %v", stat, err)
	}

	if _, err := m.Merge(ctx, "winner"); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "two\n" {
		t.Fatalf("merged a.txt = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal("merged new.txt missing")
	}
	if list, _ := m.List(ctx); len(list) != 1 || list[0].Dirty {
		// The worktree stays checked out on its branch after the merge and is
		// clean because Merge committed its work first.
		t.Fatalf("post-merge list = %+v", list)
	}
}

func TestRemoveUncommittedNeedsForce(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	m := manager(t, dir)
	wt, err := m.Create(ctx, "dirty")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "dirty", false); err == nil {
		t.Fatal("removing a dirty worktree without force should fail")
	}
	if err := m.Remove(ctx, "dirty", true); err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if list, _ := m.List(ctx); len(list) != 0 {
		t.Fatalf("worktree survived: %+v", list)
	}
}

func TestSubdirectoryResolvesToRepoRoot(t *testing.T) {
	dir := repo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m := manager(t, sub)
	want, _ := filepath.EvalSymlinks(dir)
	if m.Repo() != want {
		t.Fatalf("Repo = %q, want %q", m.Repo(), want)
	}
}

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"team-1", "a", "A.b_c-9"} {
		if err := ValidateName(ok); err != nil {
			t.Errorf("ValidateName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../x", "a/b", "-lead", "with space"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("ValidateName(%q) accepted", bad)
		}
	}
}
