package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/recipe"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/tui-go/term"
)

func newRecipeTestHost(t *testing.T, width, height int) (*Host, *term.Headless) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newTestHost(t, width, height)
}

func TestRecipeCreateUseAndClear(t *testing.T) {
	h, ht := newRecipeTestHost(t, 100, 32)

	h.Submit("/recipe new Review")
	h.Engine().RenderNow()
	if !strings.Contains(strings.Join(ht.ScreenLines(), "\n"), "Recipe “Review” created") {
		t.Fatalf("recipe create notice missing:\n%s", strings.Join(ht.ScreenLines(), "\n"))
	}

	h.Submit("/recipe")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Recipes") || !strings.Contains(screen, "Review") {
		t.Fatalf("recipe panel missing saved recipe:\n%s", screen)
	}
	h.dismissOverlay()

	h.Submit("/recipe use Review")
	h.Engine().RenderNow()
	if h.activeRecipe != "Review" {
		t.Fatalf("activeRecipe = %q, want Review", h.activeRecipe)
	}
	bound := h.recipeBindings.ForSession(h.session.ID())
	if len(bound) != 1 || bound[0].Name != "Review" {
		t.Fatalf("bindings = %#v, want Review", bound)
	}
	if system := h.recipeBindings.SystemForSession(h.session.ID()); !strings.Contains(system, "Workspace Recipe: Review") {
		t.Fatalf("bound system prompt missing recipe:\n%s", system)
	}

	h.Submit("/recipe clear")
	h.Engine().RenderNow()
	if h.activeRecipe != "" {
		t.Fatalf("activeRecipe = %q, want empty after clear", h.activeRecipe)
	}
	if got := h.recipeBindings.ForSession(h.session.ID()); len(got) != 0 {
		t.Fatalf("bindings = %#v, want empty after clear", got)
	}
}

func TestRecipeStoreIsLazyUntilCommand(t *testing.T) {
	h, _ := newRecipeTestHost(t, 90, 28)
	if h.recipes != nil {
		t.Fatal("recipe store should not be opened until /recipe is used")
	}
	h.Submit("/recipe")
	if h.recipes == nil {
		t.Fatal("recipe store should open when /recipe is invoked")
	}
	if rows := h.recipes.List(); len(rows) != 0 {
		t.Fatalf("new recipe store has %d rows, want empty", len(rows))
	}
}

func TestRecipeAutoIsDisabled(t *testing.T) {
	h, ht := newRecipeTestHost(t, 100, 32)
	if h.recipeAuto {
		t.Fatal("recipe auto-learn should be off")
	}
	h.Submit("/recipe auto on")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Automatic recipe creation is off") || !strings.Contains(screen, "/recap") {
		t.Fatalf("disabled recipe auto notice missing:\n%s", screen)
	}
	if h.recipeAuto {
		t.Fatal("/recipe auto on should not enable automatic recipe creation")
	}
	loaded, err := setting.LoadForCwd(h.cwd)
	if err != nil {
		t.Fatalf("LoadForCwd: %v", err)
	}
	if loaded.Recipe.AutoOn() || loaded.Recipe.Auto != nil {
		t.Fatalf("recipe auto setting should remain off: %+v", loaded.Recipe)
	}
}

func TestRecipesAreNotAutoCreated(t *testing.T) {
	h, ht := newRecipeTestHost(t, 100, 32)
	if h.session == nil {
		t.Fatal("expected an active session")
	}
	msgs := make([]core.Message, 0, 8)
	for i := 0; i < 8; i++ {
		msgs = append(msgs, core.UserMessage(fmt.Sprintf("fix tests and keep changes minimal %d", i), nil))
	}
	h.runtime.SetMessages(msgs)
	h.Engine().RenderNow()
	if h.recipes != nil && len(h.recipes.List()) != 0 {
		t.Fatalf("recipes should not be auto-created: %+v", h.recipes.List())
	}
	screen := strings.Join(ht.ScreenLines(), "\n")
	if strings.Contains(screen, "learned from this session") {
		t.Fatalf("unexpected auto-recipe notice:\n%s", screen)
	}

	// Manual creation still works and does not require the auto-learn path.
	h.Submit("/recipe new Manual")
	h.Engine().RenderNow()
	if h.recipes == nil || len(h.recipes.List()) != 1 || h.recipes.List()[0].Name != "Manual" {
		t.Fatalf("manual recipe not created: %+v", h.recipes)
	}
}

func TestRecipeBindingLimit(t *testing.T) {
	h, _ := newRecipeTestHost(t, 90, 28)
	for _, name := range []string{"One", "Two", "Three"} {
		h.Submit("/recipe new " + name)
	}
	h.Submit("/recipe use One")
	h.Submit("/recipe use Two")
	h.Submit("/recipe use Three")
	if got := h.recipeBindings.ForSession(h.session.ID()); len(got) != recipe.MaxBindingsPerSession {
		t.Fatalf("bindings = %d, want %d", len(got), recipe.MaxBindingsPerSession)
	}
}
