// Package worktree manages the parallel git worktrees behind /team: each
// worker gets its own checkout and branch, so several agents can edit the
// same repository at once and their results can be reviewed, merged, or
// discarded independently.
//
// Worktrees live under the repository's common git directory
// (<common>/omnia-worktrees/<name>) so they never appear in the main
// checkout's status or file listings, and branches use the omnia/team/
// namespace.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	branchPrefix   = "omnia/team/"
	worktreeSubdir = "omnia-worktrees"
)

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Worktree is one team checkout.
type Worktree struct {
	Name   string
	Branch string
	Path   string
	Head   string
	Dirty  bool
}

// Manager owns the team worktrees of one repository.
type Manager struct {
	repo   string // main checkout root
	common string // git common dir
	root   string // where team worktrees live
}

// NewManager resolves repo (which may be a subdirectory or a linked
// worktree) to its repository root and common git dir.
func NewManager(ctx context.Context, repo string) (*Manager, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return nil, errors.New("repository path is required")
	}
	top, err := gitOut(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	common, err := gitOut(ctx, repo, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	common = strings.TrimSpace(common)
	if !filepath.IsAbs(common) {
		common = filepath.Join(strings.TrimSpace(top), common)
	}
	if resolved, err := filepath.EvalSymlinks(common); err == nil {
		common = resolved
	}
	root := filepath.Join(common, worktreeSubdir)
	return &Manager{repo: strings.TrimSpace(top), common: common, root: root}, nil
}

// Repo returns the main checkout root.
func (m *Manager) Repo() string { return m.repo }

// Root returns the directory holding team worktrees.
func (m *Manager) Root() string { return m.root }

// ValidateName reports whether name is a usable worktree name.
func ValidateName(name string) error {
	if !nameRe.MatchString(strings.TrimSpace(name)) {
		return fmt.Errorf("invalid worktree name %q: use letters, digits, '.', '_' or '-'", name)
	}
	return nil
}

func (m *Manager) branch(name string) string { return branchPrefix + name }
func (m *Manager) path(name string) string   { return filepath.Join(m.root, name) }

// Create adds a worktree for name on a fresh branch at HEAD.
func (m *Manager) Create(ctx context.Context, name string) (Worktree, error) {
	if err := ValidateName(name); err != nil {
		return Worktree{}, err
	}
	if existing, ok, err := m.Get(ctx, name); err != nil {
		return Worktree{}, err
	} else if ok {
		return existing, fmt.Errorf("worktree %q already exists", name)
	}
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return Worktree{}, err
	}
	if _, err := gitOut(ctx, m.repo, "worktree", "add", "-q", "-b", m.branch(name), m.path(name), "HEAD"); err != nil {
		return Worktree{}, err
	}
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return Worktree{}, err
	}
	if !ok {
		return Worktree{}, fmt.Errorf("worktree %q was not registered after creation", name)
	}
	return wt, nil
}

// List returns every team worktree, ordered by name.
func (m *Manager) List(ctx context.Context) ([]Worktree, error) {
	out, err := gitOut(ctx, m.repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	var cur Worktree
	flush := func() {
		if cur.Branch != "" && strings.HasPrefix(cur.Branch, branchPrefix) {
			cur.Name = strings.TrimPrefix(cur.Branch, branchPrefix)
			cur.Dirty = m.dirty(ctx, cur.Path)
			list = append(list, cur)
		}
		cur = Worktree{}
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "":
			flush()
		}
	}
	flush()
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}

// Get returns the worktree called name.
func (m *Manager) Get(ctx context.Context, name string) (Worktree, bool, error) {
	if err := ValidateName(name); err != nil {
		return Worktree{}, false, err
	}
	list, err := m.List(ctx)
	if err != nil {
		return Worktree{}, false, err
	}
	for _, wt := range list {
		if wt.Name == name {
			return wt, true, nil
		}
	}
	return Worktree{}, false, nil
}

// Remove deletes a worktree and its branch. force discards uncommitted work.
func (m *Manager) Remove(ctx context.Context, name string, force bool) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return err
	}
	if ok {
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		args = append(args, wt.Path)
		if _, err := gitOut(ctx, m.repo, args...); err != nil {
			return err
		}
	}
	// The branch may outlive a worktree removed by hand; deleting it is the
	// discard the caller asked for either way.
	_, _ = gitOut(ctx, m.repo, "branch", "-D", m.branch(name))
	return nil
}

func (m *Manager) dirty(ctx context.Context, path string) bool {
	out, err := gitOut(ctx, path, "status", "--porcelain")
	return err == nil && strings.TrimSpace(out) != ""
}

// Status returns the worktree's short git status.
func (m *Manager) Status(ctx context.Context, name string) (string, error) {
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("worktree %q not found", name)
	}
	return gitOut(ctx, wt.Path, "status", "--short")
}

// Diff returns the worktree's changes against its base commit, including the
// content of untracked files, so two workers can be compared honestly.
func (m *Manager) Diff(ctx context.Context, name string) (string, error) {
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("worktree %q not found", name)
	}
	tracked, err := gitOut(ctx, wt.Path, "diff", "HEAD", "--")
	if err != nil {
		return "", err
	}
	untracked, err := gitOut(ctx, wt.Path, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(tracked)
	for _, rel := range strings.Split(strings.TrimSpace(untracked), "\n") {
		if rel == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(wt.Path, rel))
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "\ndiff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n", rel, rel, rel)
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			b.WriteString("+" + line + "\n")
		}
	}
	return b.String(), nil
}

// DiffStat summarizes a worktree's changes.
func (m *Manager) DiffStat(ctx context.Context, name string) (string, error) {
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("worktree %q not found", name)
	}
	out, err := gitOut(ctx, wt.Path, "diff", "HEAD", "--stat")
	if err != nil {
		return "", err
	}
	untracked, _ := gitOut(ctx, wt.Path, "ls-files", "--others", "--exclude-standard")
	for _, rel := range strings.Split(strings.TrimSpace(untracked), "\n") {
		if rel != "" {
			out += fmt.Sprintf(" %s (new)\n", rel)
		}
	}
	return strings.TrimSpace(out), nil
}

// CommitAll records every change in the worktree. It reports false when
// there was nothing to commit.
func (m *Manager) CommitAll(ctx context.Context, name, message string) (bool, error) {
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("worktree %q not found", name)
	}
	if !m.dirty(ctx, wt.Path) {
		return false, nil
	}
	if _, err := gitOut(ctx, wt.Path, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := gitOut(ctx, wt.Path, "commit", "-q", "-m", message); err != nil {
		return false, err
	}
	return true, nil
}

// Merge commits the worktree's changes (when any) and merges its branch into
// the main checkout's current branch.
func (m *Manager) Merge(ctx context.Context, name string) (string, error) {
	wt, ok, err := m.Get(ctx, name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("worktree %q not found", name)
	}
	if _, err := m.CommitAll(ctx, name, "team: "+name+" work"); err != nil {
		return "", err
	}
	out, err := gitOut(ctx, m.repo, "merge", "--no-edit", wt.Branch)
	if err != nil {
		return out, err
	}
	return out, nil
}

// gitOut runs git in dir and returns stdout, folding stderr into the error.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}
