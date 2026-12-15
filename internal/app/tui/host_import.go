package tui

import (
	"context"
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
	h.runImport(req)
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
			h.runImport(importcompat.Request{Options: importcompat.Options{
				Source: importcompat.Source(row.ID),
				Scope:  importcompat.ScopeBoth,
			}})
		},
		OnCancel: h.dismissOverlay,
	})
	h.showStandardCard(panel)
}

func (h *Host) runImport(req importcompat.Request) {
	opts := req.Options
	opts.WorkDir = h.cwd
	plan, err := importcompat.PlanImport(opts)
	if err != nil {
		h.addNotice(chat.NoticeError, "Import failed: "+err.Error())
		return
	}
	if req.DryRun {
		msg := "Import dry run — nothing written.\n" + plan.Summary()
		if files := formatImportFiles(plan, 12); files != "" {
			msg += fmt.Sprintf("\nWould write %d file(s):\n%s", len(plan.Writes), files)
		}
		if len(plan.Sessions) > 0 {
			msg += fmt.Sprintf("\nWould import %d session(s):\n%s", len(plan.Sessions), strings.Join(plan.SessionLines(12), "\n"))
		}
		h.addNotice(chat.NoticeInfo, msg)
		return
	}
	if len(plan.Writes) == 0 && len(plan.Sessions) == 0 {
		h.addNotice(chat.NoticeInfo, plan.Summary())
		return
	}
	filesWritten := len(plan.Writes)
	if filesWritten > 0 {
		if err := plan.Apply(); err != nil {
			h.addNotice(chat.NoticeError, "Import failed: "+err.Error())
			return
		}
	}
	var sessionResult importcompat.SessionImportResult
	if len(plan.Sessions) > 0 {
		sessionResult, err = plan.ApplySessions(context.Background(), h.cwd)
		if err != nil {
			h.addNotice(chat.NoticeError, "Import sessions failed: "+err.Error())
			return
		}
	}
	if filesWritten > 0 {
		h.reloadAfterImport()
	}
	msg := plan.Summary()
	if filesWritten > 0 {
		msg += fmt.Sprintf("\nWrote %d file(s):\n%s", filesWritten, formatImportFiles(plan, 12))
	}
	if len(plan.Sessions) > 0 {
		msg += fmt.Sprintf("\nSessions: %d imported, %d skipped.", sessionResult.Imported, sessionResult.Skipped)
		if sessionResult.Imported > 0 {
			msg += " Use /resume to open them."
		}
	}
	if filesWritten > 0 && opts.Scope != importcompat.ScopeUser && !setting.IsWorkspaceTrusted(h.cwd) {
		msg += "\nProject files are written; run /trust to activate project hooks, MCP servers, and permission rules."
	}
	if filesWritten == 0 && sessionResult.Imported == 0 {
		h.addNotice(chat.NoticeInfo, msg)
		return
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
