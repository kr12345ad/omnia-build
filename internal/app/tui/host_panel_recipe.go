package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/recipe"
	"github.com/genai-io/san/internal/runtime/reminder"
	"github.com/genai-io/san/internal/setting"
)

// /recipe is a command-invoked Workspace Recipe surface. The default session
// stays untouched: no recipe chip, panel, or prompt appears until the user
// binds one.
func (h *Host) handleRecipeCommand(args string) {
	if err := h.ensureRecipeStores(); err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	args = strings.TrimSpace(args)
	if args == "" {
		h.openRecipePanel()
		return
	}
	sub, rest, _ := strings.Cut(args, " ")
	rest = strings.TrimSpace(rest)
	switch sub {
	case "clear":
		h.clearRecipeBindings()
	case "auto":
		switch rest {
		case "on", "enable":
			h.recipeAuto = true
		case "off", "disable":
			h.recipeAuto = false
		default:
			h.recipeAuto = !h.recipeAuto
		}
		if h.recipeAuto {
			h.addNotice(chat.NoticeSuccess, "Recipe auto-learn is on. After six prompts in a session, Omnia Build saves the working style locally.")
		} else {
			h.addNotice(chat.NoticeInfo, "Recipe auto-learn is off.")
		}
	case "new":
		h.createRecipeFromSession(rest)
	case "use":
		if rest == "" {
			h.addNotice(chat.NoticeInfo, "Usage: /recipe use <name>")
			return
		}
		r, ok := h.recipes.GetByName(rest)
		if !ok {
			h.addNotice(chat.NoticeWarning, "No recipe named "+rest+".")
			return
		}
		h.applyRecipe(r)
	case "show":
		if rest == "" {
			h.addNotice(chat.NoticeInfo, "Usage: /recipe show <name>")
			return
		}
		r, ok := h.recipes.GetByName(rest)
		if !ok {
			h.addNotice(chat.NoticeWarning, "No recipe named "+rest+".")
			return
		}
		h.addNotice(chat.NoticeInfo, recipe.RecipeSystemPrompt(r))
	case "delete":
		if rest == "" {
			h.addNotice(chat.NoticeInfo, "Usage: /recipe delete <name>")
			return
		}
		r, ok := h.recipes.GetByName(rest)
		if !ok {
			h.addNotice(chat.NoticeWarning, "No recipe named "+rest+".")
			return
		}
		h.deleteRecipe(r)
	case "rename":
		h.renameRecipe(rest)
	case "export":
		h.exportRecipeCommand(rest)
	default:
		h.addNotice(chat.NoticeInfo, "Usage: /recipe [clear | new <name> | use <name> | show <name> | delete <name> | rename <old> <new> | export <name>]")
	}
}

func (h *Host) ensureRecipeStores() error {
	if h.recipes == nil {
		store, err := recipe.NewDefaultStore()
		if err != nil {
			return fmt.Errorf("recipe store unavailable: %w", err)
		}
		h.recipes = store
	}
	if h.recipeBindings == nil {
		bindings, err := recipe.NewDefaultBindingStore()
		if err != nil {
			return fmt.Errorf("recipe bindings unavailable: %w", err)
		}
		h.recipeBindings = bindings
	}
	return nil
}

func (h *Host) openRecipePanel() {
	if h.session == nil {
		h.addNotice(chat.NoticeWarning, "Open a session before using recipes.")
		return
	}
	rows := h.buildRecipeRows()
	tagline := fmt.Sprintf("%d saved · %d active in this session", len(h.recipes.List()), len(h.recipeBindings.ForSession(h.session.ID())))

	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(rows, overlay.ListPanelOptions{
		Glyph:             "🍴",
		Title:             "Recipes",
		Tagline:           tagline,
		Searchable:        true,
		ShowStatusDot:     true,
		ShowInlineDesc:    true,
		OpenDetailOnEnter: true,
		SearchHint:        "Filter recipes...",
		EmptyMessage:      "No recipes yet. Use /recipe new <name> to save this workspace.",
		Hints:             "↑/↓ navigate · Enter details · Ctrl+U use · Ctrl+X export · Ctrl+D delete · Esc close",
		Shortcuts: map[rune]string{
			'u': "use",
			'x': "export",
			'd': "delete",
		},
		ConfirmActions: map[string]string{"delete": "delete"},
		OnAction: func(row overlay.ListRow, key string) {
			r, ok := h.recipes.Get(row.ID)
			if !ok {
				panel.SetStatus("Recipe no longer exists.", true)
				return
			}
			switch key {
			case "use":
				if err := h.applyRecipe(r); err != nil {
					panel.SetStatus(err.Error(), true)
					return
				}
				panel.Reload(h.buildRecipeRows())
				panel.SetStatus(fmt.Sprintf("Using “%s” in this session.", r.Name), false)
			case "export":
				path, err := h.exportRecipe(r)
				if err != nil {
					panel.SetStatus(err.Error(), true)
					return
				}
				panel.SetStatus("Exported to "+path, false)
			case "delete":
				h.deleteRecipe(r)
				panel.Reload(h.buildRecipeRows())
				panel.SetStatus(fmt.Sprintf("Deleted “%s”.", r.Name), false)
			}
		},
		OnCancel: h.dismissOverlay,
	})
	h.showWideCard(panel)
}

func (h *Host) buildRecipeRows() []overlay.ListRow {
	recipes := h.recipes.List()
	bound := map[string]bool{}
	if h.session != nil && h.recipeBindings != nil {
		for _, b := range h.recipeBindings.ForSession(h.session.ID()) {
			bound[b.RecipeID] = true
		}
	}
	rows := make([]overlay.ListRow, 0, len(recipes))
	for _, r := range recipes {
		state := "saved"
		if bound[r.ID] {
			state = "active"
		}
		source := string(r.Source)
		if source == "" {
			source = "manual"
		}
		project := filepath.Base(strings.TrimSpace(r.Project.Directory))
		meta := source
		if project != "" && project != "." && project != string(filepath.Separator) {
			meta += " · " + project
		}
		description := firstRecipeLine(r.Habits, r.Persona, r.Conventions, r.Notes)
		if description == "" {
			description = "Saved workspace recipe"
		}
		rows = append(rows, overlay.ListRow{
			ID:          r.ID,
			Name:        r.Name,
			Meta:        meta,
			StateLabel:  state,
			Description: description,
			DetailBody:  recipe.RecipeSystemPrompt(r),
			Enabled:     bound[r.ID],
			Warning:     !bound[r.ID] && r.Source == recipe.SourceAuto,
		})
	}
	return rows
}

func firstRecipeLine(fields ...string) string {
	for _, field := range fields {
		for _, line := range strings.Split(field, "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
			if line != "" {
				return line
			}
		}
	}
	return ""
}

func (h *Host) createRecipeFromSession(name string) {
	if h.session == nil {
		h.addNotice(chat.NoticeWarning, "Open a session before creating a recipe.")
		return
	}
	if strings.TrimSpace(name) == "" {
		name = "Working style"
	}
	r := recipe.Recipe{
		Name:       name,
		NameSource: recipe.NameSourceUser,
		Project:    recipe.Project{Directory: h.cwd},
		Mode:       h.mode.String(),
		Permissions: recipe.Permissions{
			AutoApprove: h.mode == setting.ModeAutoAccept,
		},
		Source: recipe.SourceUser,
	}
	if h.currentModel != nil {
		r.Model = recipe.Model{
			ProviderID: string(h.currentModel.Provider),
			ModelID:    h.currentModel.ModelID,
		}
	}
	created, err := h.recipes.Create(r)
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Recipe “%s” created. Use /recipe to apply it.", created.Name))
}

func (h *Host) applyRecipe(r *recipe.Recipe) error {
	if h.session == nil {
		return errors.New("no active session")
	}
	if h.recipeBindings == nil {
		return errors.New("recipe bindings unavailable")
	}
	if _, err := h.recipeBindings.Set(h.session.ID(), *r); err != nil {
		return err
	}
	h.syncActiveRecipe()
	if h.reminders != nil {
		h.reminders.RequeueProvider(reminder.ProviderRecipe)
	}
	h.refreshStatus()
	h.addNotice(chat.NoticeSuccess, fmt.Sprintf(
		"“%s” is now part of this session and will be applied to your next message. Permissions are unchanged.",
		r.Name,
	))
	return nil
}

func (h *Host) clearRecipeBindings() {
	if h.session == nil || h.recipeBindings == nil {
		h.addNotice(chat.NoticeInfo, "No active recipe in this session.")
		return
	}
	if err := h.recipeBindings.Clear(h.session.ID()); err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	h.syncActiveRecipe()
	if h.reminders != nil {
		h.reminders.RequeueProvider(reminder.ProviderRecipe)
	}
	h.refreshStatus()
	h.addNotice(chat.NoticeSuccess, "Recipes removed from this session.")
}

func (h *Host) deleteRecipe(r *recipe.Recipe) {
	if err := h.recipes.Delete(r.ID); err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	if h.recipeBindings != nil && h.session != nil {
		for _, b := range h.recipeBindings.ForSession(h.session.ID()) {
			if b.RecipeID == r.ID {
				_ = h.recipeBindings.Clear(h.session.ID())
				break
			}
		}
	}
	h.syncActiveRecipe()
	if h.reminders != nil {
		h.reminders.RequeueProvider(reminder.ProviderRecipe)
	}
	h.refreshStatus()
	h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Deleted “%s”.", r.Name))
}

func (h *Host) renameRecipe(args string) {
	oldName, newName, ok := strings.Cut(args, " ")
	if !ok || strings.TrimSpace(oldName) == "" || strings.TrimSpace(newName) == "" {
		h.addNotice(chat.NoticeInfo, "Usage: /recipe rename <old> <new>")
		return
	}
	r, found := h.recipes.GetByName(strings.TrimSpace(oldName))
	if !found {
		h.addNotice(chat.NoticeWarning, "No recipe named "+strings.TrimSpace(oldName)+".")
		return
	}
	renamed, err := h.recipes.Rename(r.ID, strings.TrimSpace(newName))
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Renamed to “%s”.", renamed.Name))
}

func (h *Host) exportRecipeCommand(name string) {
	if strings.TrimSpace(name) == "" {
		h.addNotice(chat.NoticeInfo, "Usage: /recipe export <name>")
		return
	}
	r, ok := h.recipes.GetByName(strings.TrimSpace(name))
	if !ok {
		h.addNotice(chat.NoticeWarning, "No recipe named "+strings.TrimSpace(name)+".")
		return
	}
	path, err := h.exportRecipe(r)
	if err != nil {
		h.addNotice(chat.NoticeError, err.Error())
		return
	}
	h.addNotice(chat.NoticeSuccess, "Recipe exported to "+path)
}

func (h *Host) exportRecipe(r *recipe.Recipe) (string, error) {
	data, err := recipe.ExportRecipe(*r)
	if err != nil {
		return "", err
	}
	slug := recipeSlug(r.Name)
	if slug == "" {
		slug = r.ID
	}
	path := filepath.Join(h.cwd, "recipe-"+slug+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func recipeSlug(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
