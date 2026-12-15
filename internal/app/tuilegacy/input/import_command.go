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
func (c *SlashCommandController) handleImportCommand(_ context.Context, args string) (string, tea.Cmd, error) {
	req, err := importcompat.ParseArgs(strings.Fields(args))
	if err != nil {
		return err.Error() + "\n" + importcompat.Usage, nil, nil
	}
	plan, err := importcompat.PlanImport(importcompat.Options{
		Source:  req.Options.Source,
		Scope:   req.Options.Scope,
		WorkDir: c.env.Cwd,
		Force:   req.Options.Force,
	})
	if err != nil {
		return "", nil, err
	}
	summary := plan.Summary()
	if req.DryRun {
		msg := "Import dry run — nothing written.\n" + summary
		if files := formatLegacyImportFiles(plan, 12); files != "" {
			msg += fmt.Sprintf("\nWould write %d file(s):\n%s", len(plan.Writes), files)
		}
		return msg, nil, nil
	}
	if len(plan.Writes) == 0 {
		return summary, nil, nil
	}
	if err := plan.Apply(); err != nil {
		return "", nil, err
	}
	if c.env.ReloadAfterImport != nil {
		if err := c.env.ReloadAfterImport(); err != nil {
			summary += "\nImported files were written, but reloading extensions failed: " + err.Error()
		}
	}
	summary += fmt.Sprintf("\nWrote %d file(s):\n%s", len(plan.Writes), formatLegacyImportFiles(plan, 12))
	if req.Options.Scope != importcompat.ScopeUser && !setting.IsWorkspaceTrusted(c.env.Cwd) {
		summary += "\nProject files are written; run /trust to activate project hooks, MCP servers, and permission rules."
	}
	return summary, nil, nil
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
