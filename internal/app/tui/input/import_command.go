package input

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/genai-io/san/internal/importcompat"
	"github.com/genai-io/san/internal/setting"
)

// handleImportCommand migrates setup from OpenCode, Codex, or Claude Code into
// San-native files and reloads the project registries in place.
func (c *SlashCommandController) handleImportCommand(ctx context.Context, args string) (string, tea.Cmd, error) {
	req, err := importcompat.ParseArgs(strings.Fields(args))
	if err != nil {
		return err.Error() + "\n" + importcompat.Usage, nil, nil
	}
	opts := req.Options
	opts.WorkDir = c.env.Cwd
	plan, err := importcompat.PlanImport(opts)
	if err != nil {
		return "", nil, err
	}
	if req.DryRun {
		msg := "Import dry run — nothing written.\n" + plan.Summary()
		if files := formatLegacyImportFiles(plan, 12); files != "" {
			msg += fmt.Sprintf("\nWould write %d file(s):\n%s", len(plan.Writes), files)
		}
		if len(plan.Sessions) > 0 {
			msg += fmt.Sprintf("\nWould import %d session(s):\n%s", len(plan.Sessions), strings.Join(plan.SessionLines(12), "\n"))
		}
		return msg, nil, nil
	}
	if len(plan.Writes) == 0 && len(plan.Sessions) == 0 {
		return plan.Summary(), nil, nil
	}
	filesWritten := len(plan.Writes)
	if filesWritten > 0 {
		if err := plan.Apply(); err != nil {
			return "", nil, err
		}
	}
	var sessionResult importcompat.SessionImportResult
	if len(plan.Sessions) > 0 {
		sessionResult, err = plan.ApplySessions(ctx, c.env.Cwd)
		if err != nil {
			return "", nil, err
		}
	}
	if filesWritten > 0 && c.env.ReloadAfterImport != nil {
		if err := c.env.ReloadAfterImport(); err != nil {
			return "", nil, fmt.Errorf("imported files were written, but reloading extensions failed: %w", err)
		}
	}
	msg := plan.Summary()
	if filesWritten > 0 {
		msg += fmt.Sprintf("\nWrote %d file(s):\n%s", filesWritten, formatLegacyImportFiles(plan, 12))
	}
	if len(plan.Sessions) > 0 {
		msg += fmt.Sprintf("\nSessions: %d imported, %d skipped.", sessionResult.Imported, sessionResult.Skipped)
		if sessionResult.Imported > 0 {
			msg += " Use /resume to open them."
		}
	}
	if filesWritten > 0 && opts.Scope != importcompat.ScopeUser && !setting.IsWorkspaceTrusted(c.env.Cwd) {
		msg += "\nProject files are written; run /trust to activate project hooks, MCP servers, and permission rules."
	}
	return msg, nil, nil
}

func formatLegacyImportFiles(plan *importcompat.Plan, limit int) string {
	if plan == nil || len(plan.Writes) == 0 {
		return ""
	}
	paths := plan.FilePaths()
	shown := paths
	if limit > 0 && len(shown) > limit {
		shown = shown[:limit]
	}
	var b strings.Builder
	for i, path := range shown {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("  ")
		b.WriteString(path)
	}
	if len(paths) > len(shown) {
		fmt.Fprintf(&b, "\n  … and %d more", len(paths)-len(shown))
	}
	return b.String()
}
