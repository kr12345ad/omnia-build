package tui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/recipe"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
)

// maybeCaptureRecipe learns one deterministic recipe from a long session when
// the user has explicitly enabled /recipe auto. It never binds the recipe and
// never widens permissions; the user reviews it through /recipe.
func (h *Host) maybeCaptureRecipe() {
	if !h.recipeAuto || h.session == nil {
		return
	}
	if h.recipes == nil || h.recipeBindings == nil {
		if err := h.ensureRecipeStores(); err != nil {
			return
		}
	}
	sid := h.session.ID()
	if h.recipeCaptured[sid] {
		return
	}
	evidence, turns := h.recipeEvidence()
	if turns < 6 {
		return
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
