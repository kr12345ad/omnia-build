// Package changes reads a workspace's pending Git changes as reviewable
// hunks and applies per-hunk decisions: accept (stage) or revert. It is the
// engine behind the /changes review card.
//
// Everything is done through the workspace's own git repository: a hunk is a
// slice of `git diff` output, staging it is `git apply --cached`, and
// reverting it is `git apply --reverse` on the working tree. Untracked files
// have no diff, so each becomes one whole-file hunk: accepting runs
// `git add`, reverting deletes the file.
package changes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Status is a file's pending-change kind.
type Status string

const (
	Modified Status = "modified"
	Added    Status = "added"
	Deleted  Status = "deleted"
)

// Hunk is one contiguous diff block of a file.
type Hunk struct {
	Header  string   // "@@ -10,3 +10,4 @@ optional section heading"
	Lines   []string // body lines with their leading ' ', '+', '-' or '\'
	Added   int
	Removed int
}

// File is one pending change, with its hunks in diff order.
type File struct {
	Path      string
	Status    Status
	Binary    bool
	Untracked bool // no diff exists yet: the whole file is one synthetic hunk
	Hunks     []Hunk
}

// Patch renders one hunk as a stand-alone unified diff that `git apply`
// accepts for this file.
func (f File) Patch(h Hunk) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", f.Path, f.Path)
	switch {
	case f.Untracked || f.Status == Added:
		b.WriteString("new file mode 100644\n--- /dev/null\n")
		fmt.Fprintf(&b, "+++ b/%s\n", f.Path)
	case f.Status == Deleted:
		fmt.Fprintf(&b, "--- a/%s\n+++ /dev/null\n", f.Path)
	default:
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", f.Path, f.Path)
	}
	b.WriteString(h.Header)
	b.WriteString("\n")
	for _, line := range h.Lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// Load reads the workspace's pending changes: unstaged tracked edits plus
// untracked files. Staged work is already accepted and is not repeated here.
func Load(ctx context.Context, workspace string) ([]File, error) {
	if strings.TrimSpace(workspace) == "" {
		return nil, errors.New("workspace is required")
	}
	diff, err := git(ctx, workspace, "diff", "--no-color", "--no-ext-diff", "--no-renames", "-U3", "--")
	if err != nil {
		return nil, err
	}
	files := parseDiff(string(diff))
	untracked, err := untrackedFiles(ctx, workspace)
	if err != nil {
		return nil, err
	}
	for _, rel := range untracked {
		file, err := readUntracked(workspace, rel)
		if err != nil {
			continue // a file that vanished or cannot be read is not reviewable
		}
		files = append(files, file)
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// StageHunk accepts one hunk: it moves from the working tree into the index.
func StageHunk(ctx context.Context, workspace string, f File, h Hunk) error {
	if f.Untracked {
		_, err := git(ctx, workspace, "add", "--", f.Path)
		return err
	}
	return apply(ctx, workspace, f.Patch(h), "--cached")
}

// RevertHunk restores one hunk's lines in the working tree.
func RevertHunk(ctx context.Context, workspace string, f File, h Hunk) error {
	if f.Untracked {
		return os.Remove(filepath.Join(workspace, f.Path))
	}
	return apply(ctx, workspace, f.Patch(h), "--reverse")
}

// StageFile accepts every hunk of a file.
func StageFile(ctx context.Context, workspace string, f File) error {
	if f.Untracked || f.Binary {
		_, err := git(ctx, workspace, "add", "--", f.Path)
		return err
	}
	for _, h := range f.Hunks {
		if err := StageHunk(ctx, workspace, f, h); err != nil {
			return err
		}
	}
	return nil
}

// RevertFile discards every pending change of a file: tracked paths return to
// the index contents, untracked ones are deleted.
func RevertFile(ctx context.Context, workspace string, f File) error {
	if f.Untracked {
		return os.Remove(filepath.Join(workspace, f.Path))
	}
	_, err := git(ctx, workspace, "checkout", "--", f.Path)
	return err
}

// Commit records the staged changes with message and returns the short hash.
func Commit(ctx context.Context, workspace, message string) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", errors.New("commit message is required")
	}
	if _, err := git(ctx, workspace, "diff", "--cached", "--quiet"); err == nil {
		return "", errors.New("nothing staged to commit")
	}
	if _, err := git(ctx, workspace, "commit", "-m", message); err != nil {
		return "", err
	}
	out, err := git(ctx, workspace, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(string(out)), err
}

// StagedCount reports how many paths are staged and ready to commit.
func StagedCount(ctx context.Context, workspace string) (int, error) {
	out, err := git(ctx, workspace, "diff", "--cached", "--name-only")
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(string(out))), nil
}

// FullDiff renders every pending change as one patch, including the content
// of untracked files. Binary entries are listed as a comment because they have
// no textual diff to review.
func FullDiff(ctx context.Context, workspace string) (string, error) {
	files, err := Load(ctx, workspace)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, f := range files {
		if len(f.Hunks) == 0 {
			fmt.Fprintf(&b, "# %s: %s (binary or empty)\n", f.Path, f.Status)
			continue
		}
		for _, h := range f.Hunks {
			b.WriteString(f.Patch(h))
		}
	}
	return b.String(), nil
}

// Diff returns the pending diff for display (empty for untracked-only work).
func Diff(ctx context.Context, workspace string) (string, error) {
	out, err := git(ctx, workspace, "diff", "--no-color", "--no-ext-diff", "--no-renames", "--")
	return string(out), err
}

// IsRepo reports whether workspace is inside a Git work tree.
func IsRepo(ctx context.Context, workspace string) bool {
	out, err := git(ctx, workspace, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func apply(ctx context.Context, workspace, patch string, extra ...string) error {
	args := append([]string{"apply", "--whitespace=nowarn"}, extra...)
	args = append(args, "-")
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = workspace
	cmd.Stdin = strings.NewReader(patch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git apply: %s", msg)
	}
	return nil
}

func git(ctx context.Context, workspace string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=false"}, args...)...)
	cmd.Dir = workspace
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

func untrackedFiles(ctx context.Context, workspace string) ([]string, error) {
	out, err := git(ctx, workspace, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, nil
}

// maxUntrackedBytes bounds what one untracked file contributes to the card;
// bigger files are still listed but shown as binary (accept-all only).
const maxUntrackedBytes = 1 << 20

func readUntracked(workspace, rel string) (File, error) {
	path := filepath.Join(workspace, rel)
	info, err := os.Lstat(path)
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, errors.New("not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	file := File{Path: rel, Status: Added, Untracked: true}
	if len(data) > maxUntrackedBytes || bytes.IndexByte(sliceBefore(data, maxUntrackedBytes), 0) >= 0 {
		file.Binary = true
		return file, nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	h := Hunk{Header: fmt.Sprintf("@@ -0,0 +1,%d @@", len(lines))}
	for _, line := range lines {
		h.Lines = append(h.Lines, "+"+line)
		h.Added++
	}
	file.Hunks = []Hunk{h}
	return file, nil
}

func sliceBefore(data []byte, n int) []byte {
	if len(data) < n {
		return data
	}
	return data[:n]
}

// parseDiff turns unified diff text into files of hunks.
func parseDiff(text string) []File {
	var files []File
	var cur *File
	var hunk *Hunk
	flushHunk := func() {
		if cur != nil && hunk != nil {
			cur.Hunks = append(cur.Hunks, *hunk)
			hunk = nil
		}
	}
	flushFile := func() {
		flushHunk()
		if cur != nil {
			files = append(files, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flushFile()
			cur = &File{Status: Modified, Path: pathFromDiffHeader(line)}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "new file mode"):
			cur.Status = Added
		case strings.HasPrefix(line, "deleted file mode"):
			cur.Status = Deleted
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			cur.Binary = true
		case strings.HasPrefix(line, "@@ "):
			flushHunk()
			hunk = &Hunk{Header: line}
		case hunk != nil && line != "":
			switch line[0] {
			case '+':
				hunk.Added++
			case '-':
				hunk.Removed++
			case ' ', '\\':
			default:
				continue
			}
			hunk.Lines = append(hunk.Lines, line)
		}
	}
	flushFile()
	return files
}

// pathFromDiffHeader reads the b-side path of "diff --git a/x b/x".
func pathFromDiffHeader(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	if strings.HasPrefix(rest, "\"") {
		// Quoted paths are rare (core.quotepath=false covers most); take the
		// b-side quoted string when present.
		if i := strings.LastIndex(rest, " \""); i >= 0 {
			raw := strings.Trim(rest[i+1:], "\"")
			if unquoted, err := strconv.Unquote("\"" + raw + "\""); err == nil {
				return unquoted
			}
			return raw
		}
	}
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		return rest[i+3:]
	}
	return strings.TrimPrefix(rest, "a/")
}
