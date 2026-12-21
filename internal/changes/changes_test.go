package changes

import (
	"context"
	"fmt"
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

func baseContent() string {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	return b.String()
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "notes.txt", baseContent())
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadOne(t *testing.T, dir string) File {
	t.Helper()
	files, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %+v, want exactly one", files)
	}
	return files[0]
}

func TestLoadParsesTwoHunks(t *testing.T) {
	dir := repo(t)
	lines := strings.Split(baseContent(), "\n")
	lines[1] = "changed near top"
	lines[18] = "changed near bottom"
	write(t, dir, "notes.txt", strings.Join(lines, "\n"))

	f := loadOne(t, dir)
	if f.Path != "notes.txt" || f.Status != Modified || f.Binary || f.Untracked {
		t.Fatalf("file = %+v", f)
	}
	if len(f.Hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(f.Hunks))
	}
	if f.Hunks[0].Added != 1 || f.Hunks[0].Removed != 1 {
		t.Fatalf("hunk 0 = %+v", f.Hunks[0])
	}
	if !strings.HasPrefix(f.Hunks[0].Header, "@@ ") {
		t.Fatalf("header = %q", f.Hunks[0].Header)
	}
}

func TestStageHunkMovesItToTheIndex(t *testing.T) {
	dir := repo(t)
	lines := strings.Split(baseContent(), "\n")
	lines[1] = "top change"
	lines[18] = "bottom change"
	write(t, dir, "notes.txt", strings.Join(lines, "\n"))
	ctx := context.Background()
	f := loadOne(t, dir)

	if err := StageHunk(ctx, dir, f, f.Hunks[0]); err != nil {
		t.Fatalf("StageHunk: %v", err)
	}
	staged := gitRun(t, dir, "diff", "--cached", "--unified=0")
	if !strings.Contains(staged, "top change") || strings.Contains(staged, "bottom change") {
		t.Fatalf("staged diff = %s", staged)
	}
	rest, err := Load(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || len(rest[0].Hunks) != 1 || !strings.Contains(strings.Join(rest[0].Hunks[0].Lines, "\n"), "bottom change") {
		t.Fatalf("remaining = %+v", rest)
	}
	if n, err := StagedCount(ctx, dir); err != nil || n != 1 {
		t.Fatalf("StagedCount = %d, %v", n, err)
	}
}

func TestRevertHunkRestoresOnlyThatHunk(t *testing.T) {
	dir := repo(t)
	lines := strings.Split(baseContent(), "\n")
	lines[1] = "top change"
	lines[18] = "bottom change"
	write(t, dir, "notes.txt", strings.Join(lines, "\n"))
	ctx := context.Background()
	f := loadOne(t, dir)

	if err := RevertHunk(ctx, dir, f, f.Hunks[0]); err != nil {
		t.Fatalf("RevertHunk: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "notes.txt"))
	got := string(data)
	if strings.Contains(got, "top change") || !strings.Contains(got, "bottom change") {
		t.Fatalf("revert touched the wrong hunk:\n%s", got)
	}
}

func TestUntrackedFileIsOneWholeFileHunk(t *testing.T) {
	dir := repo(t)
	write(t, dir, "sub/new.txt", "hello\nworld\n")
	ctx := context.Background()
	f := loadOne(t, dir)
	if !f.Untracked || f.Status != Added || len(f.Hunks) != 1 {
		t.Fatalf("file = %+v", f)
	}
	if f.Hunks[0].Added != 2 {
		t.Fatalf("hunk = %+v", f.Hunks[0])
	}
	if err := StageFile(ctx, dir, f); err != nil {
		t.Fatalf("StageFile: %v", err)
	}
	if out := gitRun(t, dir, "diff", "--cached", "--name-only"); !strings.Contains(out, "sub/new.txt") {
		t.Fatalf("staged = %s", out)
	}
	if files, err := Load(ctx, dir); err != nil || len(files) != 0 {
		t.Fatalf("after staging: %+v, %v", files, err)
	}
}

func TestRevertFileDeletesUntrackedAndRestoresTracked(t *testing.T) {
	dir := repo(t)
	write(t, dir, "new.txt", "x\n")
	write(t, dir, "notes.txt", "rewritten\n")
	ctx := context.Background()
	files, err := Load(ctx, dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("files = %+v, %v", files, err)
	}
	for _, f := range files {
		if err := RevertFile(ctx, dir, f); err != nil {
			t.Fatalf("RevertFile %s: %v", f.Path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("untracked file should be deleted")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if string(data) != baseContent() {
		t.Fatalf("tracked file not restored:\n%s", data)
	}
	if files, err := Load(ctx, dir); err != nil || len(files) != 0 {
		t.Fatalf("after revert: %+v, %v", files, err)
	}
}

func TestFullDiffIncludesUntracked(t *testing.T) {
	dir := repo(t)
	write(t, dir, "notes.txt", strings.Replace(baseContent(), "line 02", "edited 02", 1))
	write(t, dir, "fresh.txt", "brand new\n")
	diff, err := FullDiff(context.Background(), dir)
	if err != nil {
		t.Fatalf("FullDiff: %v", err)
	}
	for _, want := range []string{"-line 02", "+edited 02", "+++ b/fresh.txt", "+brand new"} {
		if !strings.Contains(diff, want) {
			t.Errorf("diff missing %q:\n%s", want, diff)
		}
	}
}

func TestBinaryFile(t *testing.T) {
	dir := repo(t)
	write(t, dir, "blob.bin", "\x00\x01\x02")
	gitRun(t, dir, "add", "blob.bin")
	gitRun(t, dir, "commit", "-q", "-m", "binary")
	write(t, dir, "blob.bin", "\x00\x01\x03")
	f := loadOne(t, dir)
	if !f.Binary {
		t.Fatalf("file = %+v, want binary", f)
	}
}

func TestCommit(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	write(t, dir, "notes.txt", "changed\n")
	f := loadOne(t, dir)
	if err := StageFile(ctx, dir, f); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, dir, "  "); err == nil {
		t.Fatal("empty message should fail")
	}
	hash, err := Commit(ctx, dir, "review: accept notes")
	if err != nil || hash == "" {
		t.Fatalf("Commit = %q, %v", hash, err)
	}
	if out := gitRun(t, dir, "log", "-1", "--pretty=%s"); !strings.Contains(out, "review: accept notes") {
		t.Fatalf("log = %s", out)
	}
	if _, err := Commit(ctx, dir, "again"); err == nil {
		t.Fatal("committing with nothing staged should fail")
	}
}

func TestNotARepo(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	if IsRepo(ctx, dir) {
		t.Fatal("temp dir is not a repo")
	}
	if _, err := Load(ctx, dir); err == nil {
		t.Fatal("Load outside a repo should fail")
	}
}
