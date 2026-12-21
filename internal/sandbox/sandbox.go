// Package sandbox builds OS-level sandbox wrappers for locally executed shell
// commands. It is a leaf package: it depends only on the standard library so
// the shell engine can use it without pulling in application packages.
//
// macOS uses seatbelt through sandbox-exec; Linux uses bubblewrap (bwrap).
// Other platforms report the sandbox as unavailable instead of pretending.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Mode is the confinement level requested for local shell commands.
type Mode string

const (
	// ModeOff runs commands without an OS sandbox.
	ModeOff Mode = "off"
	// ModeReadOnly allows reads and execution but denies file writes outside
	// the device and temporary paths.
	ModeReadOnly Mode = "read-only"
	// ModeWorkspaceWrite additionally allows writes under the workspace.
	ModeWorkspaceWrite Mode = "workspace-write"
)

func (m Mode) String() string { return string(m) }

// Valid reports whether m is one of the recognized modes.
func (m Mode) Valid() bool {
	switch m {
	case ModeOff, ModeReadOnly, ModeWorkspaceWrite:
		return true
	default:
		return false
	}
}

// ParseMode parses a user-facing mode name. It accepts the canonical names and
// a few spelling variants, and rejects anything else so a typo cannot silently
// disable confinement.
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off", "none", "disabled":
		return ModeOff, nil
	case "read-only", "readonly", "read_only", "ro":
		return ModeReadOnly, nil
	case "workspace-write", "workspace_write", "workspacewrite", "workspace", "write":
		return ModeWorkspaceWrite, nil
	default:
		return ModeOff, fmt.Errorf("unknown sandbox mode %q (use off, read-only, or workspace-write)", s)
	}
}

// ModeFromString is the tolerant form used for settings loaded from disk: an
// unset or unrecognized value means off.
func ModeFromString(s string) Mode {
	mode, err := ParseMode(s)
	if err != nil {
		return ModeOff
	}
	return mode
}

// Profile is the resolved sandbox configuration: a mode plus whether commands
// may use the network.
type Profile struct {
	Mode    Mode `json:"mode"`
	Network bool `json:"network"`
}

// Enabled reports whether the profile asks for OS confinement.
func (p Profile) Enabled() bool {
	return p.Mode == ModeReadOnly || p.Mode == ModeWorkspaceWrite
}

func (p Profile) String() string {
	network := "network on"
	if !p.Network {
		network = "network off"
	}
	mode := p.Mode
	if mode == "" {
		mode = ModeOff
	}
	return string(mode) + " · " + network
}

// Platform names the sandbox backend this build targets: "seatbelt" on macOS,
// "bubblewrap" on Linux, and "" elsewhere. The backend may still be missing at
// run time; use Check for that.
func Platform() string { return platformName() }

// Check reports why the sandbox cannot run here, or nil when it can. A profile
// in off mode always checks clean.
func Check(profile Profile) error {
	if !profile.Enabled() {
		return nil
	}
	if _, _, reason := platformBackend(); reason != "" {
		return errors.New(reason)
	}
	return nil
}

// Wrap builds a sandboxed invocation for argv (argv[0] is the program).
//
// wrappedArgv is the invocation to execute; wrapped is the same argv rendered
// as a POSIX shell command line with single-quote escaping, for callers that
// only have a command string. ok is false with a reason when the profile is off
// or the platform sandbox is unavailable; callers must not treat the original
// argv as sandboxed in that case.
func Wrap(profile Profile, workspace string, argv []string) (wrapped string, wrappedArgv []string, ok bool, reason string) {
	if !profile.Enabled() {
		return "", argv, false, "sandbox mode is off"
	}
	if len(argv) == 0 {
		return "", nil, false, "sandbox: empty command"
	}
	if profile.Mode == ModeWorkspaceWrite {
		workspace = strings.TrimSpace(workspace)
		info, err := os.Stat(workspace)
		if workspace == "" || err != nil || !info.IsDir() {
			return "", nil, false, fmt.Sprintf("workspace-write needs an existing workspace directory (got %q)", workspace)
		}
		workspace = filepath.Clean(workspace)
	}
	wrappedArgv, ok, reason = wrapPlatform(profile, workspace, argv)
	if !ok {
		return "", nil, false, reason
	}
	return ShellJoin(wrappedArgv), wrappedArgv, true, ""
}

// ShellJoin renders argv as a POSIX shell command line. Every argument is
// single-quoted when it contains anything outside the safe set, so no argument
// can inject shell syntax.
func ShellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = ShellQuote(arg)
	}
	return strings.Join(quoted, " ")
}

// ShellQuote quotes one argument for a POSIX shell.
func ShellQuote(s string) string {
	if s != "" && isShellSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isShellSafe(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_./:=+,@%^", r):
		default:
			return false
		}
	}
	return true
}

// canonicalPaths returns each path followed by its symlink-resolved form, in
// order and without duplicates. Seatbelt matches the kernel's canonical vnode
// path, so /var/folders must also be listed as /private/var/folders.
func canonicalPaths(paths []string) []string {
	seen := make(map[string]bool, len(paths)*2)
	out := make([]string, 0, len(paths)*2)
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, p := range paths {
		p = filepath.Clean(p)
		add(p)
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			add(filepath.Clean(resolved))
		}
	}
	return out
}

// tempPaths are the writable scratch locations shared by both modes: tools
// routinely need a temp file even when the workspace is read-only.
func tempPaths() []string {
	paths := []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}
	if dir := os.TempDir(); dir != "" {
		paths = append([]string{dir}, paths...)
	}
	return paths
}

// pathWithin reports whether path is root or below it.
func pathWithin(path, root string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// profileContextKey carries a Profile through a tool execution context.
type profileContextKey struct{}

// WithProfile attaches a resolved sandbox profile to ctx.
func WithProfile(ctx context.Context, p Profile) context.Context {
	return context.WithValue(ctx, profileContextKey{}, p)
}

// ProfileFromContext returns the profile attached by WithProfile. The boolean
// distinguishes an explicit off profile from no profile at all.
func ProfileFromContext(ctx context.Context) (Profile, bool) {
	p, ok := ctx.Value(profileContextKey{}).(Profile)
	return p, ok
}
