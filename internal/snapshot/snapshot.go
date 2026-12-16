// Package snapshot stores per-call workspace file snapshots outside the
// worktree so /undo can restore files changed by reverted assistant tool calls.
//
// Snapshots use an internal bare git repository under the session directory.
// Git is only an object store and file hasher here: the workspace's own .git
// directory is never read or written, and repositories without git work too.
package snapshot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/genai-io/san/internal/infra/atomicfile"
)

const changesDirName = "changes"

// Tracker captures and restores workspace snapshots for one recorded session.
type Tracker struct {
	dir       string
	workspace string

	mu     sync.Mutex
	inited bool
	git    string
}

// DirForSessionID returns the snapshot store directory for a session ID in a
// project store's project directory.
func DirForSessionID(projectDir, sessionID string) string {
	projectDir, sessionID = strings.TrimSpace(projectDir), strings.TrimSpace(sessionID)
	if projectDir == "" || sessionID == "" {
		return ""
	}
	return filepath.Join(projectDir, "snapshots", sessionID)
}

// DirForSession returns the snapshot store directory for a session's events
// file. It lives under the project's snapshots/ directory (not inside the
// publish-once session directory) so capture never blocks draft publication.
func DirForSession(sessionPath string) string {
	sessionPath = strings.TrimSpace(sessionPath)
	if sessionPath == "" {
		return ""
	}
	sessionDir := filepath.Dir(sessionPath)
	return DirForSessionID(filepath.Dir(filepath.Dir(sessionDir)), filepath.Base(sessionDir))
}

// NewTracker creates a tracker rooted at dir for workspace. The git repository
// is initialized lazily on first capture.
func NewTracker(dir, workspace string) *Tracker {
	return &Tracker{dir: strings.TrimSpace(dir), workspace: strings.TrimSpace(workspace)}
}

// TrackerForSession derives a session's snapshot tracker from its events path
// and workspace root, returning nil when either is unavailable.
func TrackerForSession(sessionPath, workspace string) *Tracker {
	dir := DirForSession(sessionPath)
	workspace = strings.TrimSpace(workspace)
	if dir == "" || workspace == "" {
		return nil
	}
	return NewTracker(dir, workspace)
}

// Workspace returns the root directory tracked by this tracker.
func (t *Tracker) Workspace() string {
	if t == nil {
		return ""
	}
	return t.workspace
}

// Entry records the workspace trees before and after one tool call and the
// workspace-relative paths that changed between them.
type Entry struct {
	CallID string   `json:"call_id"`
	Before string   `json:"before"`
	After  string   `json:"after"`
	Paths  []string `json:"paths,omitempty"`
}

// RollbackResult summarizes restoring a set of reverted tool calls.
type RollbackResult struct {
	Calls    int      // snapshot entries applied
	Restored []string // unique workspace-relative paths restored
	Err      error
}

func (t *Tracker) validate() error {
	if t == nil {
		return errors.New("snapshot tracker unavailable")
	}
	if t.dir == "" {
		return errors.New("snapshot directory unavailable")
	}
	if t.workspace == "" {
		return errors.New("snapshot workspace unavailable")
	}
	info, err := os.Stat(t.workspace)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("snapshot workspace is not a directory: %s", t.workspace)
	}
	return nil
}

func (t *Tracker) ensureLocked() error {
	if t.inited {
		if t.git == "" {
			return errors.New("git executable unavailable")
		}
		return nil
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("git unavailable: %w", err)
	}
	t.git = git
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return err
	}
	configPath := filepath.Join(t.dir, "config")
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		cmd := exec.Command(git, "init", "--bare", "--quiet", t.dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("init snapshot store: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	// A bare repository rejects work-tree commands; this internal store is
	// only ever addressed with an explicit --work-tree.
	cmd := exec.Command(git, "config", "--file", configPath, "core.bare", "false")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("configure snapshot store: %w: %s", err, strings.TrimSpace(string(out)))
	}
	t.inited = true
	return nil
}

func (t *Tracker) gitEnv() []string {
	env := append(os.Environ(), "")
	env[len(env)-1] = "GIT_DIR=" + t.dir
	env = append(env,
		"GIT_WORK_TREE="+t.workspace,
		"GIT_INDEX_FILE="+filepath.Join(t.dir, "index"),
		"GIT_TERMINAL_PROMPT=0",
	)
	return env
}

func (t *Tracker) runGit(withEnv bool, args ...string) ([]byte, error) {
	cmd := exec.Command(t.git, args...)
	if withEnv {
		cmd.Env = t.gitEnv()
	} else {
		cmd.Env = append(os.Environ(), "GIT_DIR="+t.dir, "GIT_TERMINAL_PROMPT=0")
	}
	cmd.Dir = t.workspace
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// Capture records the current workspace tree and returns its tree object id.
// The internal index is reused so unchanged files are not re-hashed; ignored
// files follow the workspace's own .gitignore rules.
func (t *Tracker) Capture() (string, error) {
	if err := t.validate(); err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.ensureLocked(); err != nil {
		return "", err
	}
	if _, err := t.runGit(true, "-c", "core.autocrlf=false", "-c", "core.quotepath=false", "add", "-A"); err != nil {
		return "", err
	}
	out, err := t.runGit(true, "-c", "core.quotepath=false", "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(string(out))
	if tree == "" {
		return "", errors.New("snapshot produced empty tree")
	}
	return tree, nil
}

func (t *Tracker) entryPath(callID string) string {
	sum := sha256.Sum256([]byte(callID))
	return filepath.Join(t.dir, changesDirName, hex.EncodeToString(sum[:])+".json")
}

// Record persists the changed paths between before and after for callID.
// Calls with no file changes are not stored.
func (t *Tracker) Record(callID, before, after string) error {
	callID = strings.TrimSpace(callID)
	if callID == "" || before == "" || after == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.ensureLocked(); err != nil {
		return err
	}
	paths, err := t.changedPathsLocked(before, after)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	entry := Entry{CallID: callID, Before: before, After: after, Paths: paths}
	return atomicfile.WriteJSON(t.entryPath(callID), entry, 0o600)
}

func (t *Tracker) changedPathsLocked(before, after string) ([]string, error) {
	out, err := t.runGit(false, "-c", "core.quotepath=false", "diff-tree", "-r", "--no-commit-id", "--name-only", "-z", "--no-renames", before, after)
	if err != nil {
		return nil, err
	}
	fields := bytes.Split(out, []byte{0})
	paths := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		path := string(field)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	return paths, nil
}

func (t *Tracker) readEntry(callID string) (Entry, bool, error) {
	path := t.entryPath(callID)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	var entry Entry
	if err := json.Unmarshal(data, &entry); err != nil {
		return Entry{}, false, fmt.Errorf("read snapshot entry %s: %w", callID, err)
	}
	if entry.CallID != callID {
		return Entry{}, false, fmt.Errorf("snapshot entry %s does not match %s", entry.CallID, callID)
	}
	return entry, true, nil
}

// RestoreCall restores the paths changed by callID to their before-tree state.
func (t *Tracker) RestoreCall(callID string) ([]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.restoreCallLocked(callID, false)
}

func (t *Tracker) restoreCallLocked(callID string, after bool) ([]string, error) {
	if strings.TrimSpace(callID) == "" {
		return nil, nil
	}
	if err := t.validate(); err != nil {
		return nil, err
	}
	entry, ok, err := t.readEntry(callID)
	if err != nil || !ok {
		return nil, err
	}
	if err := t.ensureLocked(); err != nil {
		return nil, err
	}
	tree := entry.Before
	if after {
		tree = entry.After
	}
	var restored []string
	var errs []error
	for _, rel := range entry.Paths {
		if err := t.restorePathLocked(tree, rel); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			continue
		}
		restored = append(restored, rel)
	}
	return restored, errors.Join(errs...)
}

// Rollback restores the given calls in order. Callers reverting a turn should
// pass call IDs newest first so earlier versions win for repeatedly edited
// files. Calls without snapshot entries (old sessions or read-only calls) are
// skipped.
func (t *Tracker) Rollback(callIDs []string) (RollbackResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.restoreEntriesLocked(callIDs, false)
}

// Redo restores the given calls to their after-tree state in the given order.
// Callers restoring a reverted turn should pass call IDs oldest first so the
// latest call's version wins for repeatedly edited files.
func (t *Tracker) Redo(callIDs []string) (RollbackResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.restoreEntriesLocked(callIDs, true)
}

func (t *Tracker) restoreEntriesLocked(callIDs []string, after bool) (RollbackResult, error) {
	if len(callIDs) == 0 {
		return RollbackResult{}, nil
	}
	if err := t.validate(); err != nil {
		return RollbackResult{}, err
	}
	hasEntries := false
	for _, callID := range callIDs {
		if strings.TrimSpace(callID) == "" {
			continue
		}
		if _, err := os.Stat(t.entryPath(callID)); err == nil {
			hasEntries = true
			break
		}
	}
	if !hasEntries {
		return RollbackResult{}, nil
	}
	if err := t.ensureLocked(); err != nil {
		return RollbackResult{}, err
	}
	var result RollbackResult
	seen := map[string]bool{}
	var errs []error
	for _, callID := range callIDs {
		if strings.TrimSpace(callID) == "" {
			continue
		}
		entry, ok, err := t.readEntry(callID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		result.Calls++
		restored, err := t.restoreCallLocked(entry.CallID, after)
		if err != nil {
			errs = append(errs, err)
		}
		for _, path := range restored {
			if !seen[path] {
				seen[path] = true
				result.Restored = append(result.Restored, path)
			}
		}
	}
	result.Err = errors.Join(errs...)
	return result, result.Err
}

type treeEntry struct {
	mode string
	kind string
	hash string
}

func (t *Tracker) lookupTreeEntryLocked(tree, rel string) (treeEntry, bool, error) {
	out, err := t.runGit(false, "-c", "core.quotepath=false", "ls-tree", "-z", tree, "--", rel)
	if err != nil {
		return treeEntry{}, false, err
	}
	// -z records are "<mode> <type> <hash>\t<path>\0".
	for _, record := range bytes.Split(out, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		meta, _, ok := strings.Cut(string(record), "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 {
			continue
		}
		return treeEntry{mode: fields[0], kind: fields[1], hash: fields[2]}, true, nil
	}
	return treeEntry{}, false, nil
}

func safeWorkspacePath(workspace, rel string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == "" || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe snapshot path %q", rel)
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, clean)
	if target != root && !strings.HasPrefix(target, root+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe snapshot path %q", rel)
	}
	return target, nil
}

func (t *Tracker) restorePathLocked(beforeTree, rel string) error {
	target, err := safeWorkspacePath(t.workspace, rel)
	if err != nil {
		return err
	}
	entry, exists, err := t.lookupTreeEntryLocked(beforeTree, rel)
	if err != nil {
		return err
	}
	if !exists {
		return t.removePathLocked(target)
	}
	if entry.kind != "blob" {
		// Submodules and other non-blob entries cannot be materialized from
		// blobs; leave them untouched instead of writing incorrect contents.
		return nil
	}
	content, err := t.runGit(false, "-c", "core.quotepath=false", "cat-file", "blob", entry.hash)
	if err != nil {
		return err
	}
	if entry.mode == "120000" {
		if err := t.removePathLocked(target); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.Symlink(string(content), target)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if info, err := os.Lstat(target); err == nil {
		if info.IsDir() {
			return fmt.Errorf("cannot restore file over directory %s", target)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(target); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	perm := os.FileMode(0o644)
	if entry.mode == "100755" {
		perm = 0o755
	}
	if err := os.WriteFile(target, content, perm); err != nil {
		return err
	}
	return os.Chmod(target, perm)
}

func (t *Tracker) removePathLocked(target string) error {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("cannot remove directory %s as a restored-away file", target)
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	root, err := filepath.Abs(t.workspace)
	if err != nil {
		return nil
	}
	for dir := filepath.Dir(target); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			break
		}
	}
	return nil
}

// ShouldSnapshotTool reports whether a tool may mutate the workspace. Pure
// read/network/interaction tools are skipped because capturing before and after
// them cannot contribute to file rollback.
func ShouldSnapshotTool(name string) bool {
	switch name {
	case "Read", "LSP", "WebFetch", "WebSearch", "Skill", "AskUserQuestion", "SendMessage", "AgentStop", "Cron":
		return false
	default:
		return true
	}
}
