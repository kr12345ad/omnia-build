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

func TestRecipeAutoToggle(t *testing.T) {
	h, _ := newRecipeTestHost(t, 90, 28)
	if !h.recipeAuto {
		t.Fatal("recipe auto-learn should default on")
	}
	if h.recipeAfterMessages != setting.DefaultRecipeAfterMessages {
		t.Fatalf("recipeAfterMessages = %d, want %d", h.recipeAfterMessages, setting.DefaultRecipeAfterMessages)
	}
	h.Submit("/recipe auto 4")
	if !h.recipeAuto || h.recipeAfterMessages != 4 {
		t.Fatalf("recipe auto threshold not applied: auto=%v after=%d", h.recipeAuto, h.recipeAfterMessages)
	}
	loaded, err := setting.LoadForCwd(h.cwd)
	if err != nil {
		t.Fatalf("LoadForCwd: %v", err)
	}
	if loaded.Recipe.Auto == nil || !*loaded.Recipe.Auto || loaded.Recipe.AfterMessages != 4 {
		t.Fatalf("recipe settings not persisted: %+v", loaded.Recipe)
	}
	h.Submit("/recipe auto off")
	if h.recipeAuto {
		t.Fatal("recipe auto-learn did not turn off")
	}
	loaded, err = setting.LoadForCwd(h.cwd)
	if err != nil {
		t.Fatalf("LoadForCwd: %v", err)
	}
	if loaded.Recipe.Auto == nil || *loaded.Recipe.Auto {
		t.Fatalf("recipe auto off not persisted: %+v", loaded.Recipe)
	}
	h.Submit("/recipe auto on")
	if !h.recipeAuto {
		t.Fatal("recipe auto-learn did not turn on")
	}
}

func TestRecipeAutoCapturesAfterThreshold(t *testing.T) {
	h, ht := newRecipeTestHost(t, 100, 32)
	if h.session == nil {
		t.Fatal("expected an active session")
	}
	t.Cleanup(func() { h.runtime.SetMessages(nil) })
	makeMessages := func(n int) []core.Message {
		msgs := make([]core.Message, 0, n)
		for i := 0; i < n; i++ {
			msgs = append(msgs, core.UserMessage(fmt.Sprintf("fix tests and keep changes minimal %d", i), nil))
		}
		return msgs
	}

	// Below the threshold no recipe is auto-created and the store stays lazy.
	h.runtime.SetMessages(makeMessages(5))
	h.maybeCaptureRecipe()
	if h.recipes != nil {
		t.Fatalf("recipe store opened below threshold: %d recipes", len(h.recipes.List()))
	}

	// At the default threshold (6 prompts), the recipe is generated without
	// any /recipe new command.
	h.runtime.SetMessages(makeMessages(6))
	h.maybeCaptureRecipe()
	h.Engine().RenderNow()
	if h.recipes == nil {
		t.Fatal("recipe store not opened for auto-capture")
	}
	rows := h.recipes.List()
	if len(rows) != 1 || rows[0].Source != recipe.SourceAuto || rows[0].SourceSessionID != h.session.ID() {
		t.Fatalf("auto recipes = %+v, want one SourceAuto recipe for this session", rows)
	}
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "learned from this session") || !strings.Contains(screen, "Use /recipe to review it") {
		t.Fatalf("auto-capture notice missing:\n%s", screen)
	}

	// A session captures at most once.
	h.maybeCaptureRecipe()
	if got := len(h.recipes.List()); got != 1 {
		t.Fatalf("recipes after second check = %d, want 1", got)
	}

	// A custom threshold delays capture until that many prompts.
	h2, _ := newRecipeTestHost(t, 100, 32)
	h2.recipeAfterMessages = 8
	h2.runtime.SetMessages(makeMessages(7))
	h2.maybeCaptureRecipe()
	if h2.recipes != nil {
		t.Fatal("custom threshold 8 captured at 7 prompts")
	}
	h2.runtime.SetMessages(makeMessages(8))
	h2.maybeCaptureRecipe()
	if h2.recipes == nil || len(h2.recipes.List()) != 1 {
		t.Fatalf("custom threshold 8 did not capture at 8 prompts")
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
