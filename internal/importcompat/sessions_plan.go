package importcompat

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// sessionCandidate is a cheaply discovered source session; load parses its
// transcript only if it is selected for import.
type sessionCandidate struct {
	Source    Source
	ID        string
	SessionID string
	ParentID  string
	Title     string
	Directory string
	CreatedAt time.Time
	UpdatedAt time.Time
	Size      int64
	load      func() (*ImportedSession, error)
}

// planSessionsForSources selects sessions using the current-session env vars,
// an explicit ID, or recent sessions belonging to the current project.
func planSessionsForSources(p *planner, sources []Source) {
	opts := p.opts
	if opts.SessionID != "" && opts.Current {
		p.warn("skipped session import: --session and --current are mutually exclusive")
		return
	}

	addSession := func(sess *ImportedSession) bool {
		if sess == nil || len(sess.Items) == 0 {
			return false
		}
		p.plan.Sessions = append(p.plan.Sessions, *sess)
		p.plan.bump(kindSession, 1)
		return true
	}

	if opts.SessionID != "" {
		found := false
		for _, source := range sources {
			sess, err := loadSessionByID(p, source, opts.SessionID)
			if err != nil {
				p.warn("skipped %s session %q: %v", source, opts.SessionID, err)
				continue
			}
			if addSession(sess) {
				found = true
			}
		}
		if !found {
			p.warn("session %q was not found in %s", opts.SessionID, sourceNames(sources))
		}
		return
	}

	if opts.Current {
		found := false
		for _, source := range sources {
			id := currentSessionID(source, opts.Getenv)
			if id == "" {
				continue
			}
			sess, err := loadSessionByID(p, source, id)
			if err != nil {
				p.warn("skipped current %s session %q: %v", source, id, err)
				continue
			}
			if addSession(sess) {
				found = true
			} else if sess == nil {
				p.warn("current %s session %q was not found", source, id)
			}
		}
		if !found {
			p.warn("no current session detected for %s (set the agent's session env var or use --session <id>)", sourceNames(sources))
		}
		return
	}

	projectRoot := opts.projectRoot()
	workDir := opts.WorkDir
	limit := opts.SessionLimit
	if limit <= 0 {
		limit = 20
	}
	var candidates []sessionCandidate
	for _, source := range sources {
		list, err := listProjectSessionCandidates(p, source, workDir, projectRoot)
		if err != nil {
			p.warn("skipped %s sessions: %v", source, err)
			continue
		}
		candidates = append(candidates, list...)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ai, aj := candidates[i].UpdatedAt, candidates[j].UpdatedAt
		if !ai.Equal(aj) {
			return ai.After(aj)
		}
		if candidates[i].Source != candidates[j].Source {
			return candidates[i].Source < candidates[j].Source
		}
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.After(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})

	seen := make(map[string]bool)
	added := 0
	for _, candidate := range candidates {
		if added >= limit {
			break
		}
		key := string(candidate.Source) + "\x00" + candidate.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		sess, err := candidate.load()
		if err != nil {
			p.warn("skipped %s session %q: %v", candidate.Source, candidate.ID, err)
			continue
		}
		if addSession(sess) {
			added++
		}
	}
	if added == 0 {
		p.warn("no recent sessions for %s matched %s (use --session <id> or --current)", sourceNames(sources), workDir)
	}
}

func currentSessionID(source Source, getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	var names []string
	switch source {
	case SourceOpenCode:
		names = []string{"OPENCODE_SESSION_ID"}
	case SourceCodex:
		names = []string{"CODEX_THREAD_ID", "CODEX_SESSION_ID"}
	case SourceClaude:
		names = []string{"CLAUDE_SESSION_ID", "CLAUDE_CODE_SESSION_ID"}
	}
	for _, name := range names {
		if id := strings.TrimSpace(getenv(name)); id != "" {
			return id
		}
	}
	return ""
}

func sourceNames(sources []Source) string {
	if len(sources) == 1 {
		return string(sources[0])
	}
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, string(source))
	}
	return strings.Join(names, "/")
}

func loadSessionByID(p *planner, source Source, id string) (*ImportedSession, error) {
	switch source {
	case SourceOpenCode:
		return loadOpenCodeSessionByID(p, id)
	case SourceClaude:
		return loadClaudeSessionByID(p, id)
	case SourceCodex:
		return loadCodexSessionByID(p, id)
	default:
		return nil, fmt.Errorf("unsupported session source %q", source)
	}
}

func listProjectSessionCandidates(p *planner, source Source, workDir, projectRoot string) ([]sessionCandidate, error) {
	var all []sessionCandidate
	var err error
	switch source {
	case SourceOpenCode:
		all, err = listOpenCodeSessionCandidates(p)
	case SourceClaude:
		all, err = listClaudeSessionCandidates(p)
	case SourceCodex:
		all, err = listCodexSessionCandidates(p)
	default:
		return nil, fmt.Errorf("unsupported session source %q", source)
	}
	if err != nil {
		return nil, err
	}
	filtered := all[:0]
	for _, candidate := range all {
		if sessionDirectoryMatches(candidate.Directory, workDir, projectRoot) {
			filtered = append(filtered, candidate)
		}
	}
	return filtered, nil
}

func sessionDirectoryMatches(directory, workDir, projectRoot string) bool {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return false
	}
	if !isAbsoluteAny(directory) {
		return false
	}
	dir := canonicalPath(directory)
	if dir == canonicalPath(projectRoot) || dir == canonicalPath(workDir) {
		return true
	}
	if isWithinDir(projectRoot, dir) {
		return true
	}
	return isWithinDir(workDir, dir)
}

func isAbsoluteAny(path string) bool {
	return len(path) > 0 && (path[0] == '/' || (len(path) > 2 && path[1] == ':' && (path[2] == '/' || path[2] == '\\')))
}
