// Package importcompat migrates configuration, instructions, extensions, MCP
// servers, hooks, and permissions from OpenCode, Codex CLI, and Claude Code
// into San-native files under ~/.san and <project>/.san.
package importcompat

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/genai-io/san/internal/infra/atomicfile"
)

// Source identifies an agent product to import from.
type Source string

const (
	SourceOpenCode Source = "opencode"
	SourceCodex    Source = "codex"
	SourceClaude   Source = "claude"
	SourceAll      Source = "all"
)

// Scope selects which configuration scopes to import.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeUser    Scope = "user"
	ScopeBoth    Scope = "both"
)

// Options configures one import.
type Options struct {
	Source Source
	Scope  Scope
	// WorkDir is the project working directory. Empty defaults to os.Getwd.
	WorkDir string
	// HomeDir is the user's home directory. Empty defaults to os.UserHomeDir.
	HomeDir string
	// Getenv overrides environment lookup. Nil uses os.Getenv.
	Getenv func(string) string
	// Force replaces existing differing files and MCP servers instead of
	// skipping them. Settings always merge additively.
	Force bool
	// Sessions also imports conversation transcripts. SessionLimit caps recent
	// project sessions when Sessions is set (0 uses 20). SessionID imports one
	// explicit source session; Current uses the active agent session env var
	// (for example OPENCODE_SESSION_ID) instead.
	Sessions     bool
	SessionID    string
	Current      bool
	SessionLimit int
}

// FileWrite is one planned file write.
type FileWrite struct {
	Path   string
	Data   []byte
	Mode   fs.FileMode
	Kind   string
	Origin string
}

// Plan is the immutable result of scanning sources. Apply writes it; a plan
// with no Apply call is a dry run. ApplySessions writes imported conversations
// into the San project session store.
type Plan struct {
	Source   Source
	Scope    Scope
	Writes   []FileWrite
	Sessions []ImportedSession
	Counts   map[string]int
	Warnings []string
}

const (
	kindAgent        = "agent"
	kindSkill        = "skill"
	kindCommand      = "command"
	kindInstruction  = "instruction"
	kindRule         = "rule"
	kindMCP          = "mcp"
	kindHook         = "hook"
	kindPermission   = "permission"
	kindEnv          = "env"
	kindSetting      = "setting"
	kindSession      = "session"
	defaultWritePerm = fs.FileMode(0o644)
)

func (p *Plan) bump(kind string, n int) {
	if n <= 0 {
		return
	}
	if p.Counts == nil {
		p.Counts = make(map[string]int)
	}
	p.Counts[kind] += n
}

func (p *Plan) warn(format string, args ...any) {
	if p == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	if msg == "" {
		return
	}
	for _, existing := range p.Warnings {
		if existing == msg {
			return
		}
	}
	p.Warnings = append(p.Warnings, msg)
}

// Summary renders a human-readable import summary. It is suitable for both
// dry-run output and the UI notice after Apply.
func (p *Plan) Summary() string {
	if p == nil {
		return "Nothing to import."
	}
	order := []struct {
		key, label string
	}{
		{kindAgent, "agent(s)"},
		{kindSkill, "skill(s)"},
		{kindCommand, "command(s)"},
		{kindInstruction, "instruction file(s)"},
		{kindRule, "rule file(s)"},
		{kindMCP, "MCP server(s)"},
		{kindHook, "hook handler(s)"},
		{kindPermission, "permission rule(s)"},
		{kindEnv, "env var(s)"},
		{kindSetting, "setting(s)"},
		{kindSession, "session(s)"},
	}
	var parts []string
	for _, item := range order {
		if n := p.Counts[item.key]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, item.label))
		}
	}
	var b strings.Builder
	if len(parts) == 0 {
		fmt.Fprintf(&b, "Import %s (%s): nothing new to import.", p.Source, p.Scope)
	} else {
		fmt.Fprintf(&b, "Import %s (%s): %s.", p.Source, p.Scope, strings.Join(parts, ", "))
	}
	if len(p.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, w := range p.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Apply writes the planned files to disk.
func (p *Plan) Apply() error {
	if p == nil {
		return nil
	}
	for _, w := range p.Writes {
		mode := w.Mode
		if mode == 0 {
			mode = defaultWritePerm
		}
		if err := atomicfile.Write(w.Path, w.Data, mode); err != nil {
			return err
		}
	}
	return nil
}

func normalizePath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(path)
}

func canonicalPath(path string) string {
	path = normalizePath(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func resolveOptions(opts Options) (Options, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return opts, err
		}
		opts.WorkDir = wd
	}
	if opts.HomeDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return opts, err
		}
		opts.HomeDir = home
	}
	opts.WorkDir = canonicalPath(opts.WorkDir)
	opts.HomeDir = canonicalPath(opts.HomeDir)
	if opts.Scope == "" {
		opts.Scope = ScopeBoth
	}
	if opts.Source == "" {
		opts.Source = SourceAll
	}
	if opts.SessionLimit <= 0 {
		opts.SessionLimit = 20
	}
	return opts, nil
}

func (o Options) userSanRoot() string { return filepath.Join(o.HomeDir, ".san") }
func (o Options) projectRoot() string {
	return projectRoot(o.WorkDir)
}
func (o Options) projectSanRoot() string {
	return filepath.Join(o.projectRoot(), ".san")
}
func (o Options) localSanRoot() string {
	return localDir(o.WorkDir)
}
func (o Options) env(name string) string { return o.Getenv(name) }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
