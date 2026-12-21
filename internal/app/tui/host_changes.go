package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/changes"
)

const changesUsage = "Usage:\n" +
	"  /changes                  review pending changes hunk by hunk\n" +
	"  /changes diff             print the pending diff\n" +
	"  /changes commit <message> commit accepted (staged) hunks"

// handleChangesCommand is the /changes entry point.
func (h *Host) handleChangesCommand(args string) {
	args = strings.TrimSpace(args)
	if args == "" {
		h.openChangesPanel()
		return
	}
	verb, rest, _ := strings.Cut(args, " ")
	switch verb {
	case "diff":
		diff, err := changes.Diff(context.Background(), h.cwd)
		if err != nil {
			h.addNotice(chat.NoticeError, "Changes unavailable: "+err.Error())
			return
		}
		if strings.TrimSpace(diff) == "" {
			h.addNotice(chat.NoticeInfo, "No pending changes.")
			return
		}
		h.addNotice(chat.NoticeInfo, diff)
	case "commit":
		h.commitChanges(strings.TrimSpace(rest))
	default:
		h.addNotice(chat.NoticeWarning, changesUsage)
	}
}

// commitChanges records the staged hunks and reports the new commit.
func (h *Host) commitChanges(message string) {
	if strings.TrimSpace(message) == "" {
		h.addNotice(chat.NoticeWarning, "A commit message is required: /changes commit <message>")
		return
	}
	hash, err := changes.Commit(context.Background(), h.cwd, message)
	if err != nil {
		h.addNotice(chat.NoticeError, "Commit failed: "+err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Committed %s · %s", hash, message))
}

// openChangesPanel shows pending changes as one row per hunk. Accepting a
// hunk stages it; reverting restores it in the working tree; discarding a file
// throws away all of its pending hunks.
func (h *Host) openChangesPanel() {
	ctx := context.Background()
	if !changes.IsRepo(ctx, h.cwd) {
		h.addNotice(chat.NoticeWarning, "No Git repository here; /changes needs one.")
		return
	}
	var panel *overlay.ListPanel
	var files []changes.File
	load := func() []overlay.ListRow {
		loaded, err := changes.Load(ctx, h.cwd)
		if err != nil {
			if panel != nil {
				panel.SetStatus(err.Error(), true)
			}
			return nil
		}
		files = loaded
		return changesRows(files)
	}
	panel = overlay.NewListPanel(load(), overlay.ListPanelOptions{
		Glyph:             "±",
		Title:             "Review Changes",
		Tagline:           "accept a hunk to stage it, or revert it in the working tree",
		Searchable:        true,
		ShowStatusDot:     true,
		ShowInlineDesc:    true,
		OpenDetailOnEnter: true,
		SearchHint:        "Filter by path or diff text...",
		EmptyMessage:      "No pending changes",
		Hints:             "↑/↓ navigate · Enter diff · Ctrl+A accept · Ctrl+R revert hunk · Ctrl+X discard file · Ctrl+G commit · Esc close",
		Shortcuts:         map[rune]string{'a': "accept", 'r': "revert", 'x': "revert-file", 'g': "commit"},
		ConfirmActions:    map[string]string{"revert": "revert", "revert-file": "discard"},
		OnAction: func(row overlay.ListRow, key string) {
			file, hunk, ok := changeRowTarget(files, row)
			if !ok {
				return
			}
			wholeFile := len(file.Hunks) == 0
			switch key {
			case "accept":
				if wholeFile {
					if err := changes.StageFile(ctx, h.cwd, file); err != nil {
						panel.SetStatus("Accept failed: "+err.Error(), true)
						return
					}
					panel.Reload(load())
					panel.SetStatus("Accepted "+file.Path, false)
					return
				}
				if err := changes.StageHunk(ctx, h.cwd, file, hunk); err != nil {
					panel.SetStatus("Accept failed: "+err.Error(), true)
					return
				}
				panel.Reload(load())
				panel.SetStatus("Accepted "+row.Name, false)
			case "revert":
				if wholeFile {
					if err := changes.RevertFile(ctx, h.cwd, file); err != nil {
						panel.SetStatus("Revert failed: "+err.Error(), true)
						return
					}
					panel.Reload(load())
					panel.SetStatus("Reverted "+file.Path, false)
					return
				}
				if err := changes.RevertHunk(ctx, h.cwd, file, hunk); err != nil {
					panel.SetStatus("Revert failed: "+err.Error(), true)
					return
				}
				panel.Reload(load())
				panel.SetStatus("Reverted "+row.Name, false)
			case "revert-file":
				if err := changes.RevertFile(ctx, h.cwd, file); err != nil {
					panel.SetStatus("Discard failed: "+err.Error(), true)
					return
				}
				panel.Reload(load())
				panel.SetStatus("Discarded all changes to "+file.Path, false)
			case "commit":
				h.dismissOverlay()
				h.openChangesCommitPrompt()
			}
		},
		OnCancel: h.dismissOverlay,
	})
	h.showWideCard(panel)
}

// openChangesCommitPrompt asks for a commit message, then commits the hunks
// accepted so far.
func (h *Host) openChangesCommitPrompt() {
	if n, err := changes.StagedCount(context.Background(), h.cwd); err == nil && n == 0 {
		h.addNotice(chat.NoticeInfo, "Nothing staged yet: accept a hunk first with Ctrl+A.")
		return
	}
	var prompt *overlay.TextPrompt
	prompt = overlay.NewTextPrompt(
		"Commit message",
		"Enter commits the accepted hunks · Esc cancels",
		func(value string, ok bool) {
			h.dismissDockedPromptIf(prompt)
			if !ok || strings.TrimSpace(value) == "" {
				return
			}
			h.commitChanges(value)
		},
	)
	h.showDockedPrompt(prompt)
}

// changesRows renders each hunk as its own reviewable row. Untracked and
// binary files get one row each since they have no hunk structure.
func changesRows(files []changes.File) []overlay.ListRow {
	var rows []overlay.ListRow
	for _, file := range files {
		if len(file.Hunks) == 0 {
			rows = append(rows, overlay.ListRow{
				ID:          file.Path + "\x000",
				Name:        file.Path,
				Meta:        string(file.Status),
				StateLabel:  changeStateLabel(file),
				Description: "binary file · Ctrl+A accept · Ctrl+X discard",
				SearchText:  file.Path,
				Enabled:     true,
			})
			continue
		}
		for i, hunk := range file.Hunks {
			name := file.Path
			if i > 0 {
				name = fmt.Sprintf("%s · hunk %d", file.Path, i+1)
			}
			rows = append(rows, overlay.ListRow{
				ID:          fmt.Sprintf("%s\x00%d", file.Path, i),
				Name:        name,
				Meta:        fmt.Sprintf("+%d -%d", hunk.Added, hunk.Removed),
				StateLabel:  changeStateLabel(file),
				Description: changePreview(hunk),
				DetailBody:  hunk.Header + "\n" + strings.Join(hunk.Lines, "\n"),
				SearchText:  file.Path + "\n" + strings.Join(hunk.Lines, "\n"),
				Enabled:     true,
			})
		}
	}
	return rows
}

func changeStateLabel(file changes.File) string {
	label := string(file.Status)
	if file.Untracked {
		label = "new file"
	}
	if file.Binary {
		label += " · binary"
	}
	return label
}

// changePreview is the first changed line of a hunk, trimmed for a row.
func changePreview(hunk changes.Hunk) string {
	for _, line := range hunk.Lines {
		if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") {
			if preview := strings.TrimSpace(line[1:]); preview != "" {
				return preview
			}
		}
	}
	if hunk.Header != "" {
		return hunk.Header
	}
	return "no textual changes"
}

// changeRowTarget resolves a row ID back to its file and hunk in the loaded
// snapshot the row was built from.
func changeRowTarget(files []changes.File, row overlay.ListRow) (changes.File, changes.Hunk, bool) {
	path, idxText, ok := strings.Cut(row.ID, "\x00")
	if !ok {
		return changes.File{}, changes.Hunk{}, false
	}
	for _, file := range files {
		if file.Path != path {
			continue
		}
		idx, err := strconv.Atoi(idxText)
		if err != nil || idx < 0 {
			return file, changes.Hunk{}, false
		}
		if idx >= len(file.Hunks) {
			// Whole-file rows (binary or not yet diffable) carry no hunk.
			return file, changes.Hunk{}, true
		}
		return file, file.Hunks[idx], true
	}
	return changes.File{}, changes.Hunk{}, false
}
