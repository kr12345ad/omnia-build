package tui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/recipe"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
)

func (h *Host) handleRecipeAuto(arg string) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	switch arg {
	case "on", "enable":
		h.recipeAuto = true
	case "off", "disable":
		h.recipeAuto = false
	case "":
		h.recipeAuto = !h.recipeAuto
	default:
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 || n > setting.MaxRecipeAfterMessages {
			h.addNotice(chat.NoticeInfo, fmt.Sprintf("Usage: /recipe auto [on | off | 1-%d]", setting.MaxRecipeAfterMessages))
			return
		}
		h.recipeAuto = true
		h.recipeAfterMessages = n
	}
	if h.recipeAfterMessages <= 0 {
		h.recipeAfterMessages = setting.DefaultRecipeAfterMessages
	}
	if err := setting.SaveRecipeSettings(h.cwd, setting.ScopeUser, setting.RecipeSettings{
		Auto:          &h.recipeAuto,
		AfterMessages: h.recipeAfterMessages,
	}); err != nil {
		h.addNotice(chat.NoticeWarning, "Recipe auto-learn changed for this session, but saving settings failed: "+err.Error())
		return
	}
	if h.recipeAuto {
		h.addNotice(chat.NoticeSuccess, fmt.Sprintf(
			"Recipe auto-learn is on. After %d prompt(s) in a session, Omnia Build saves the working style locally.",
			h.recipeCaptureThreshold(),
		))
	} else {
		h.addNotice(chat.NoticeInfo, "Recipe auto-learn is off.")
	}
}

func (h *Host) recipeCaptureThreshold() int {
	if h.recipeAfterMessages > 0 {
		return h.recipeAfterMessages
	}
	return setting.DefaultRecipeAfterMessages
}

// maybeCaptureRecipe learns one deterministic recipe from a long session.
// Auto-learn is on by default (opt out with /recipe auto off); a session is
// captured once after the configured number of user prompts. It never binds
// the recipe and never widens permissions; the user reviews it through /recipe.
func (h *Host) maybeCaptureRecipe() {
	if !h.recipeAuto || h.session == nil {
		return
	}
	sid := h.session.ID()
	if h.recipeCaptured[sid] {
		return
	}
	evidence, turns := h.recipeEvidence()
	if turns < h.recipeCaptureThreshold() {
		return
	}
	if h.recipes == nil || h.recipeBindings == nil {
		if err := h.ensureRecipeStores(); err != nil {
			return
		}
	}
	// An automatic recipe owned by this session acts like Omnia's persisted
	// capture marker: reopening a captured session must not capture again.
	for _, r := range h.recipes.List() {
		if r.Source == recipe.SourceAuto && r.SourceSessionID == sid {
			h.recipeCaptured[sid] = true
			return
		}
	}
	bindings := h.recipeBindings.ForSession(sid)
	boundID := ""
	if len(bindings) > 0 {
		boundID = bindings[len(bindings)-1].RecipeID
	}
	snap := h.session.Snapshot()
	plan := recipe.SelectCapture(recipe.CaptureInput{
		Session: recipe.CaptureSession{
			ID:            sid,
			Child:         snap.Identity().Parent != nil,
			Captured:      h.recipeCaptured[sid],
			BoundRecipeID: boundID,
		},
		Evidence: evidence,
		Project:  recipe.Project{Directory: h.cwd},
		Model:    h.currentRecipeModel(),
		Bindings: bindings,
		Existing: h.recipes.List(),
		Now:      time.Now(),
	})
	switch plan.Action {
	case recipe.CaptureSkip:
		if plan.Reason != recipe.ReasonInsufficientEvidence {
			h.recipeCaptured[sid] = true
		}
	case recipe.CaptureCreate, recipe.CaptureEvolve:
		captured, err := recipe.ApplyCapture(h.recipes, plan)
		if err != nil {
			return
		}
		h.recipeCaptured[sid] = true
		action := "learned"
		if plan.Action == recipe.CaptureEvolve {
			action = "updated"
		}
		h.addNotice(chat.NoticeSuccess, fmt.Sprintf(
			"Recipe “%s” %s from this session. Use /recipe to review it.",
			captured.Name, action,
		))
	}
}

func (h *Host) currentRecipeModel() recipe.Model {
	if h.currentModel == nil {
		return recipe.Model{}
	}
	return recipe.Model{
		ProviderID: string(h.currentModel.Provider),
		ModelID:    h.currentModel.ModelID,
	}
}

func (h *Host) recipeEvidence() (recipe.Evidence, int) {
	if h.runtime == nil {
		return recipe.Evidence{}, 0
	}
	rows := session.ChatRows(h.runtime.Messages())
	var prompts, commands, files []string
	for _, row := range rows {
		if row.Role == core.ChatUser && row.ToolResult == nil {
			if text := strings.TrimSpace(row.Content); text != "" {
				prompts = append(prompts, text)
			}
		}
		for _, call := range row.ToolCalls {
			var args map[string]any
			if err := json.Unmarshal([]byte(call.Input), &args); err != nil {
				continue
			}
			switch call.Name {
			case "Bash", "PowerShell":
				if command, _ := args["command"].(string); strings.TrimSpace(command) != "" {
					commands = append(commands, command)
				}
			case "Edit", "Write":
				if path, _ := args["file_path"].(string); path != "" {
					files = append(files, path)
				}
			case "Patch":
				raw, _ := args["files"].([]any)
				for _, item := range raw {
					entry, _ := item.(map[string]any)
					if path, _ := entry["path"].(string); path != "" {
						files = append(files, path)
					}
				}
			}
		}
	}
	files = uniqueEvidence(files)
	return recipe.Evidence{
		Prompts:      uniqueEvidence(prompts),
		Files:        files,
		ChangedFiles: files,
		Commands:     uniqueEvidence(commands),
		AutoApprove:  h.mode == setting.ModeAutoAccept,
		Terminal:     true,
		Mode:         h.mode.String(),
		ProjectName:  filepath.Base(h.cwd),
	}, len(prompts)
}

func uniqueEvidence(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
