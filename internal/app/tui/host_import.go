package tui

import (
	"fmt"
	"strings"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/importcompat"
	"github.com/genai-io/san/internal/setting"
)

// handleImportCommand implements /import. Bare /import opens a source picker
// with live detection; /import <source> [flags] converts immediately and can
// preview with --dry-run.
func (h *Host) handleImportCommand(args string) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		h.openImportSourcePanel()
		return
	}
	req, err := importcompat.ParseArgs(fields)
	if err != nil {
		h.addNotice(chat.NoticeWarning, err.Error()+"\n"+importcompat.Usage)
		return
	}
	h.runImport(req.Options.Source, req.Options.Scope, req.Options.Force, req.DryRun)
}

func (h *Host) openImportSourcePanel() {
	type sourceChoice struct {
		id          string
		name        string
		description string
	}
	choices := []sourceChoice{
		{id: string(importcompat.SourceClaude), name: "Claude Code", description: "CLAUDE.md, .claude agents/commands/skills/rules, settings, hooks, and MCP servers"},
		{id: string(importcompat.SourceCodex), name: "Codex CLI", description: "config.toml, AGENTS.md, prompts, agents, skills, rules, hooks, and MCP servers"},
		{id: string(importcompat.SourceOpenCode), name: "OpenCode", description: "opencode.json[c], agents, commands, skills, instructions, permissions, and MCP servers"},
		{id: string(importcompat.SourceAll), name: "All sources", description: "Import Claude Code, Codex, and OpenCode in deterministic order"},
	}
	rows := make([]overlay.ListRow, 0, len(choices))
	for _, choice := range choices {
		plan, err := importcompat.PlanImport(importcompat.Options{
			Source:  importcompat.Source(choice.id),
			Scope:   importcompat.ScopeBoth,
			WorkDir: h.cwd,
		})
		meta := "nothing new"
		description := choice.description
		if err != nil {
			meta = "error"
			description = err.Error()
		} else if len(plan.Writes) > 0 {
			meta = fmt.Sprintf("%d file(s)", len(plan.Writes))
		}
		rows = append(rows, overlay.ListRow{
			ID:          choice.id,
			Name:        choice.name,
			Meta:        meta,
			Description: description,
			Warning:     err != nil,
		})
	}
	panel := overlay.NewListPanel(rows, overlay.ListPanelOptions{
		Glyph:          "⇥",
		Title:          "Import Setup",
		Tagline:        "convert OpenCode, Codex, and Claude Code config into San-native files",
		Searchable:     true,
		ShowInlineDesc: true,
		SearchHint:     "Type to filter sources...",
		EmptyMessage:   "No import sources",
		Hints:          "↑/↓ navigate · Enter import · Esc cancel",
		OnAction: func(row overlay.ListRow, _ string) {
			h.dismissOverlay()
			h.runImport(importcompat.Source(row.ID), importcompat.ScopeBoth, false, false)
		},
		OnCancel: h.dismissOverlay,
	})
	h.showStandardCard(panel)
}

func (h *Host) runImport(source importcompat.Source, scope importcompat.Scope, force, dryRun bool) {
	plan, err := importcompat.PlanImport(importcompat.Options{
		Source:  source,
		Scope:   scope,
		WorkDir: h.cwd,
		Force:   force,
	})
	if err != nil {
		h.addNotice(chat.NoticeError, "Import failed: "+err.Error())
		return
	}
	summary := plan.Summary()
	if dryRun {
		msg := "Import dry run — nothing written.\n" + summary
		if files := formatImportFiles(plan, 12); files != "" {
			msg += fmt.Sprintf("\nWould write %d file(s):\n%s", len(plan.Writes), files)
		}
		h.addNotice(chat.NoticeInfo, msg)
		return
	}
	if len(plan.Writes) == 0 {
		h.addNotice(chat.NoticeInfo, summary)
		return
	}
	if err := plan.Apply(); err != nil {
		h.addNotice(chat.NoticeError, "Import failed: "+err.Error())
		return
	}
	h.reloadAfterImport()
	msg := summary + fmt.Sprintf("\nWrote %d file(s):\n%s", len(plan.Writes), formatImportFiles(plan, 12))
	if scope != importcompat.ScopeUser && !setting.IsWorkspaceTrusted(h.cwd) {
		msg += "\nProject files are written; run /trust to activate project hooks, MCP servers, and permission rules."
	}
	h.addNotice(chat.NoticeSuccess, msg)
}

// reloadAfterImport refreshes settings, extension registries, instruction
// caches, and MCP connections so imported files take effect without a restart.
func (h *Host) reloadAfterImport() {
	if h.settings != nil {
		_ = h.settings.Reload(h.cwd)
	}
	if err := h.reloadExtensionCatalogs(); err != nil {
		h.addNotice(chat.NoticeWarning, "Imported files written, but reloading extensions failed: "+err.Error())
	}
	h.refreshMemoryContext(h.cwd, "import")
	h.autoConnectMCP()
}

func formatImportFiles(plan *importcompat.Plan, limit int) string {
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
