package importcompat

import (
	"errors"
	"fmt"
	"strings"
)

// Request is a parsed /import invocation shared by the TUI hosts.
type Request struct {
	Options Options
	DryRun  bool
}

// ParseArgs parses the argument string accepted by the /import command:
//
//	[opencode|codex|claude|all] [--scope user|project|both] [--force] [--dry-run]
//	[--sessions] [--session ID | --current] [--limit N]
//
// It accepts both slash-style "--scope project" and "--scope=project" forms.
// An empty argument list selects all sources and both scopes.
func ParseArgs(args []string) (Request, error) {
	req := Request{Options: Options{Source: SourceAll, Scope: ScopeBoth}}
	sourceSet := false
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		switch {
		case arg == "--force" || arg == "-f":
			req.Options.Force = true
		case arg == "--dry-run" || arg == "-n":
			req.DryRun = true
		case arg == "--sessions":
			req.Options.Sessions = true
		case arg == "--current":
			req.Options.Sessions = true
			req.Options.Current = true
		case arg == "--session":
			if i+1 >= len(args) {
				return req, errors.New("--session requires a session ID")
			}
			i++
			id := strings.TrimSpace(args[i])
			if id == "" {
				return req, errors.New("--session requires a non-empty session ID")
			}
			req.Options.Sessions = true
			req.Options.SessionID = id
		case strings.HasPrefix(arg, "--session="):
			id := strings.TrimSpace(strings.TrimPrefix(arg, "--session="))
			if id == "" {
				return req, errors.New("--session requires a non-empty session ID")
			}
			req.Options.Sessions = true
			req.Options.SessionID = id
		case arg == "--limit":
			if i+1 >= len(args) {
				return req, errors.New("--limit requires a positive number")
			}
			i++
			limit, err := parseSessionLimit(args[i])
			if err != nil {
				return req, err
			}
			req.Options.Sessions = true
			req.Options.SessionLimit = limit
		case strings.HasPrefix(arg, "--limit="):
			limit, err := parseSessionLimit(strings.TrimPrefix(arg, "--limit="))
			if err != nil {
				return req, err
			}
			req.Options.Sessions = true
			req.Options.SessionLimit = limit
		case arg == "--scope" || arg == "-s":
			if i+1 >= len(args) {
				return req, errors.New("--scope requires a value: user, project, or both")
			}
			i++
			scope, err := ScopeFromString(args[i])
			if err != nil {
				return req, err
			}
			req.Options.Scope = scope
		case strings.HasPrefix(arg, "--scope="):
			scope, err := ScopeFromString(strings.TrimPrefix(arg, "--scope="))
			if err != nil {
				return req, err
			}
			req.Options.Scope = scope
		case arg == "--user":
			req.Options.Scope = ScopeUser
		case arg == "--project":
			req.Options.Scope = ScopeProject
		case strings.HasPrefix(arg, "-"):
			return req, fmt.Errorf("unknown import option %q", arg)
		default:
			if sourceSet {
				return req, fmt.Errorf("unexpected argument %q (source already selected)", arg)
			}
			source, err := SourceFromString(arg)
			if err != nil {
				return req, err
			}
			req.Options.Source = source
			sourceSet = true
		}
	}
	if req.Options.SessionID != "" && req.Options.Current {
		return req, errors.New("--session and --current are mutually exclusive")
	}
	return req, nil
}

func parseSessionLimit(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errors.New("--limit requires a positive number")
	}
	limit := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid --limit %q: want a positive number", raw)
		}
		limit = limit*10 + int(r-'0')
		if limit > 1000 {
			return 0, errors.New("--limit must be at most 1000")
		}
	}
	if limit <= 0 {
		return 0, errors.New("--limit requires a positive number")
	}
	return limit, nil
}

// FilePaths returns the planned destination paths in stage order.
func (p *Plan) FilePaths() []string {
	if p == nil {
		return nil
	}
	paths := make([]string, 0, len(p.Writes))
	for _, w := range p.Writes {
		paths = append(paths, w.Path)
	}
	return paths
}

// Usage is the shared /import help line.
const Usage = "Usage: /import [opencode|codex|claude|all] [--scope user|project|both] [--force] [--dry-run] [--sessions] [--session ID | --current] [--limit N]"

// SessionLines renders a short human-readable list of planned sessions.
func (p *Plan) SessionLines(limit int) []string {
	if p == nil || len(p.Sessions) == 0 {
		return nil
	}
	shown := p.Sessions
	if limit > 0 && len(shown) > limit {
		shown = shown[:limit]
	}
	lines := make([]string, 0, len(shown)+1)
	for _, sess := range shown {
		title := strings.TrimSpace(sess.Title)
		if title == "" {
			title = sess.SourceID
		}
		lines = append(lines, fmt.Sprintf("  [%s] %s (%s, %d message(s))", sess.Source, title, sess.SourceID, sess.MessageCount()))
	}
	if len(p.Sessions) > len(shown) {
		lines = append(lines, fmt.Sprintf("  … and %d more session(s)", len(p.Sessions)-len(shown)))
	}
	return lines
}
