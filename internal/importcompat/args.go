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
	return req, nil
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
const Usage = "Usage: /import [opencode|codex|claude|all] [--scope user|project|both] [--force] [--dry-run]"
