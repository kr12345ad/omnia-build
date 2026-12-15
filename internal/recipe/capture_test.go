package recipe

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func captureExisting(id, name string, src Source, sessionID string) *Recipe {
	ns := NameSourceUser
	if src == SourceAuto {
		ns = NameSourceAuto
	}
	return &Recipe{
		ID:              id,
		Name:            name,
		NameSource:      ns,
		CreatedAt:       testNow.Add(-time.Hour),
		UpdatedAt:       testNow.Add(-time.Hour),
		Project:         Project{Directory: "/repo"},
		Source:          src,
		SourceSessionID: sessionID,
	}
}

func captureEvidence() Evidence {
	return Evidence{
		Prompts:      []string{"Fix the bug concisely."},
		Commands:     []string{"go test ./..."},
		ChangedFiles: []string{"main.go"},
		ProjectName:  "Acme",
	}
}

func TestSelectCaptureCreatesRecipe(t *testing.T) {
	ev := Evidence{
		Prompts:      []string{"Fix the bug concisely."},
		ChangedFiles: []string{"a.go"},
		ProjectFiles: []string{"AGENTS.md", "go.mod"},
		Commands:     []string{"go test ./...", "gofmt -w ."},
		AutoApprove:  true,
		Scopes:       []string{"bash"},
		Mode:         "default",
		Agent:        "build",
		ProjectName:  "Acme",
	}
	in := CaptureInput{
		Session:  CaptureSession{ID: "sess-1"},
		Evidence: ev,
		Project:  Project{Directory: "/work/acme", Worktree: "/work/acme-wt"},
		Layout:   Layout{Panels: []string{"chat", "terminal"}, Sidebar: "files", Focus: "chat"},
		Model:    Model{ProviderID: "openai", ModelID: "gpt-5", Variant: "high"},
		Now:      testNow,
	}
	plan := SelectCapture(in)
	if plan.Action != CaptureCreate || plan.Reason != ReasonCreated {
		t.Fatalf("plan = %+v, want create/created", plan)
	}
	if plan.RecipeID != "" {
		t.Errorf("create plan recipeId = %q, want empty", plan.RecipeID)
	}
	r := plan.Recipe
	if r == nil {
		t.Fatal("create plan has nil recipe")
	}
	if r.Name != "Acme" || r.NameSource != NameSourceAuto {
		t.Errorf("name/nameSource = %q/%q", r.Name, r.NameSource)
	}
	if r.Source != SourceAuto || r.SourceSessionID != "sess-1" || r.Frozen {
		t.Errorf("source = %q session=%q frozen=%v", r.Source, r.SourceSessionID, r.Frozen)
	}
	if !r.CreatedAt.Equal(testNow) || !r.UpdatedAt.Equal(testNow) {
		t.Errorf("timestamps = %v/%v", r.CreatedAt, r.UpdatedAt)
	}
	if !reflect.DeepEqual(r.Project, in.Project) || !reflect.DeepEqual(r.Layout, in.Layout) || !reflect.DeepEqual(r.Model, in.Model) {
		t.Errorf("workspace fields not copied: project=%+v layout=%+v model=%+v", r.Project, r.Layout, r.Model)
	}
	if r.Mode != "default" || r.Agent != "build" || !r.Permissions.AutoApprove || !slices.Equal(r.Permissions.Scopes, []string{"bash"}) {
		t.Errorf("settings = mode=%q agent=%q permissions=%+v", r.Mode, r.Agent, r.Permissions)
	}
	for _, want := range []string{"Prefers concise responses.", "Typically fixes bugs and debugs issues."} {
		if !strings.Contains(r.Persona, want) {
			t.Errorf("persona = %q, want %q", r.Persona, want)
		}
	}
	for _, want := range []string{"Runs tests via go test.", "Runs lint/format via gofmt.", "Runs with auto-approve enabled."} {
		if !strings.Contains(r.Habits, want) {
			t.Errorf("habits = %q, want %q", r.Habits, want)
		}
	}
	if !strings.Contains(r.Conventions, "Primary language: Go.") {
		t.Errorf("conventions = %q", r.Conventions)
	}
	if !slices.Equal(r.PinnedContext, []string{"AGENTS.md", "go.mod"}) {
		t.Errorf("pinned context = %v", r.PinnedContext)
	}
	if _, err := Normalize(*r); err != nil {
		t.Errorf("proposed recipe is not normalized: %v", err)
	}
	if again := SelectCapture(in); !reflect.DeepEqual(again, plan) {
		t.Errorf("SelectCapture not deterministic:\n%+v\n%+v", plan, again)
	}
}

func TestSelectCaptureNameSelection(t *testing.T) {
	in := CaptureInput{
		Session:  CaptureSession{ID: "sess-1"},
		Evidence: captureEvidence(),
		Now:      testNow,
	}
	in.Existing = []*Recipe{
		captureExisting("rcp_a", "Acme", SourceUser, ""),
		captureExisting("rcp_b", "acme 2", SourceUser, ""),
	}
	if got := SelectCapture(in).Recipe.Name; got != "Acme 3" {
		t.Errorf("name with collisions = %q, want Acme 3", got)
	}

	in.Existing = nil
	in.Evidence.ProjectName = ""
	in.Project = Project{Directory: "/work/My App/"}
	if got := SelectCapture(in).Recipe.Name; got != "My App" {
		t.Errorf("name from directory = %q, want My App", got)
	}

	in.Project = Project{}
	if got := SelectCapture(in).Recipe.Name; got != defaultAutoName {
		t.Errorf("fallback name = %q, want %q", got, defaultAutoName)
	}
	in.Evidence.ProjectName = "https://github.com/org/repo?tab=readme"
	if got := SelectCapture(in).Recipe.Name; got != "repo" {
		t.Errorf("name from URL = %q, want repo", got)
	}
	in.Evidence.ProjectName = "example.com"
	if got := SelectCapture(in).Recipe.Name; got != "example-com" {
		t.Errorf("name from domain = %q, want example-com", got)
	}

	for raw, want := range map[string]string{
		"  Acme   Corp ":                  "Acme Corp",
		`C:\Users\me\project\`:            "project",
		"../..":                           "",
		"https://example.com/":            "example-com",
		"https://example.com/team/my-app": "my-app",
	} {
		if got := autoNameBase(raw); got != want {
			t.Errorf("autoNameBase(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSelectCaptureSkips(t *testing.T) {
	ev := captureEvidence()
	owned := captureExisting("rcp_owned", "Owned", SourceAuto, "sess-1")
	frozenOwned := captureExisting("rcp_owned_frozen", "Frozen Owned", SourceAuto, "sess-1")
	frozenOwned.Frozen = true
	userRecipe := captureExisting("rcp_user", "User Recipe", SourceUser, "")
	frozenAuto := captureExisting("rcp_auto_frozen", "Frozen Auto", SourceAuto, "sess-other")
	frozenAuto.Frozen = true

	var many []*Recipe
	for i := range MaxRecipes {
		many = append(many, captureExisting(fmt.Sprintf("rcp_%03d", i), fmt.Sprintf("Recipe %03d", i), SourceUser, ""))
	}

	cases := []struct {
		name string
		in   CaptureInput
		want string
	}{
		{
			name: "missing session id",
			in:   CaptureInput{Session: CaptureSession{}, Evidence: ev},
			want: ReasonMissingSession,
		},
		{
			name: "child flag",
			in:   CaptureInput{Session: CaptureSession{ID: "sess-1", Child: true}, Evidence: ev},
			want: ReasonChildSession,
		},
		{
			name: "child parent id",
			in:   CaptureInput{Session: CaptureSession{ID: "sess-1", ParentID: "parent"}, Evidence: ev},
			want: ReasonChildSession,
		},
		{
			name: "frozen session",
			in:   CaptureInput{Session: CaptureSession{ID: "sess-1", Frozen: true}, Evidence: ev},
			want: ReasonFrozenSession,
		},
		{
			name: "insufficient evidence",
			in:   CaptureInput{Session: CaptureSession{ID: "sess-1"}, Evidence: Evidence{ProjectName: " "}},
			want: ReasonInsufficientEvidence,
		},
		{
			name: "captured session",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1", Captured: true},
				Evidence: ev,
				Existing: []*Recipe{owned},
			},
			want: ReasonAlreadyCaptured,
		},
		{
			name: "bound to user recipe",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1", BoundRecipeID: "rcp_user"},
				Evidence: ev,
				Existing: []*Recipe{userRecipe},
			},
			want: ReasonBoundRecipe,
		},
		{
			name: "bound via binding store snapshot",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1"},
				Evidence: ev,
				Bindings: []Binding{{RecipeID: "rcp_user"}},
				Existing: []*Recipe{userRecipe},
			},
			want: ReasonBoundRecipe,
		},
		{
			name: "bound to missing recipe",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1", BoundRecipeID: "rcp_missing"},
				Evidence: ev,
			},
			want: ReasonBoundRecipe,
		},
		{
			name: "bound to frozen auto recipe",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1"},
				Evidence: ev,
				Bindings: []Binding{{RecipeID: "rcp_auto_frozen"}},
				Existing: []*Recipe{frozenAuto},
			},
			want: ReasonFrozenRecipe,
		},
		{
			name: "owned frozen auto recipe",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-1"},
				Evidence: ev,
				Existing: []*Recipe{frozenOwned},
			},
			want: ReasonFrozenRecipe,
		},
		{
			name: "recipe limit",
			in: CaptureInput{
				Session:  CaptureSession{ID: "sess-new"},
				Evidence: ev,
				Existing: many,
			},
			want: ReasonRecipeLimit,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := SelectCapture(tc.in)
			if plan.Action != CaptureSkip || plan.Reason != tc.want {
				t.Fatalf("plan = %+v, want skip/%s", plan, tc.want)
			}
			if plan.Recipe != nil || plan.RecipeID != "" {
				t.Errorf("skip plan carried recipe: %+v", plan)
			}
		})
	}
}

func TestSelectCaptureEvolvesOwnedAutoRecipe(t *testing.T) {
	owned := &Recipe{
		ID:              "rcp_owned",
		Name:            "Acme",
		NameSource:      NameSourceAuto,
		CreatedAt:       testNow.Add(-2 * time.Hour),
		UpdatedAt:       testNow.Add(-time.Hour),
		Project:         Project{Directory: "/old"},
		Mode:            "plan",
		Agent:           "explore",
		Model:           Model{ProviderID: "p", ModelID: "m"},
		Layout:          Layout{Focus: "chat"},
		Permissions:     Permissions{Scopes: []string{"bash"}},
		Persona:         "- Prefers concise responses.",
		Habits:          "- Prefers terminal-driven workflows.",
		Conventions:     "- Primary language: Go.",
		Notes:           "old notes",
		PinnedContext:   []string{"README.md"},
		Source:          SourceAuto,
		SourceSessionID: "sess-1",
	}
	original := cloneRecipe(*owned)
	in := CaptureInput{
		Session: CaptureSession{ID: "sess-1"},
		Evidence: Evidence{
			Prompts:      []string{"Be concise. Fix the bug carefully."},
			ChangedFiles: []string{"a.go"},
			ProjectFiles: []string{"README.md", "AGENTS.md", "go.mod"},
			Commands:     []string{"go test ./...", "go vet ./..."},
			AutoApprove:  true,
			Mode:         "default",
			Agent:        "build",
			Scopes:       []string{"edit"},
		},
		Project:  Project{Directory: "/new"},
		Layout:   Layout{Focus: "other"},
		Model:    Model{ModelID: "new"},
		Existing: []*Recipe{owned},
		Now:      testNow,
	}
	plan := SelectCapture(in)
	if plan.Action != CaptureEvolve || plan.Reason != ReasonEvolved || plan.RecipeID != "rcp_owned" {
		t.Fatalf("plan = %+v, want evolve rcp_owned", plan)
	}
	r := plan.Recipe
	if r.ID != "rcp_owned" || r.Name != "Acme" || r.NameSource != NameSourceAuto || r.Source != SourceAuto || r.SourceSessionID != "sess-1" {
		t.Errorf("identity/provenance changed: %+v", r)
	}
	if !r.CreatedAt.Equal(owned.CreatedAt) || !r.UpdatedAt.Equal(testNow) {
		t.Errorf("timestamps = %v/%v", r.CreatedAt, r.UpdatedAt)
	}
	if r.Project.Directory != "/old" || r.Layout.Focus != "chat" || r.Model.ModelID != "m" {
		t.Errorf("user workspace fields overwritten: project=%+v layout=%+v model=%+v", r.Project, r.Layout, r.Model)
	}
	if r.Mode != "default" || r.Agent != "build" {
		t.Errorf("mode/agent = %q/%q", r.Mode, r.Agent)
	}
	if !r.Permissions.AutoApprove || !slices.Equal(r.Permissions.Scopes, []string{"bash", "edit"}) {
		t.Errorf("permissions = %+v", r.Permissions)
	}
	if count := strings.Count(r.Persona, "Prefers concise responses."); count != 1 {
		t.Errorf("persona duplicate count = %d: %q", count, r.Persona)
	}
	for _, want := range []string{"Prefers concise responses.", "Typically fixes bugs and debugs issues."} {
		if !strings.Contains(r.Persona, want) {
			t.Errorf("persona = %q, want %q", r.Persona, want)
		}
	}
	for _, want := range []string{"Prefers terminal-driven workflows.", "Works in default mode.", "Uses the build agent.", "Runs tests via go test.", "Runs with auto-approve enabled."} {
		if !strings.Contains(r.Habits, want) {
			t.Errorf("habits = %q, want %q", r.Habits, want)
		}
	}
	for _, want := range []string{"Primary language: Go.", "Follow repository instructions in AGENTS.md.", "Uses Go modules (go.mod)."} {
		if !strings.Contains(r.Conventions, want) {
			t.Errorf("conventions = %q, want %q", r.Conventions, want)
		}
	}
	if count := strings.Count(r.Conventions, "Primary language: Go."); count != 1 {
		t.Errorf("conventions duplicate count = %d: %q", count, r.Conventions)
	}
	if !slices.Equal(r.PinnedContext, []string{"README.md", "AGENTS.md", "go.mod"}) {
		t.Errorf("pinned context = %v", r.PinnedContext)
	}
	if !strings.Contains(r.Notes, "prompts=1") || r.Notes == "old notes" {
		t.Errorf("notes = %q, want refreshed evidence summary", r.Notes)
	}
	if !reflect.DeepEqual(*owned, original) {
		t.Error("SelectCapture mutated an Existing recipe in place")
	}
}

func TestSelectCaptureEvolvesBoundAutoRecipe(t *testing.T) {
	ownedByOther := captureExisting("rcp_auto", "Auto Recipe", SourceAuto, "sess-a")
	userRecipe := captureExisting("rcp_user", "User Recipe", SourceUser, "")
	ev := captureEvidence()

	in := CaptureInput{
		Session:  CaptureSession{ID: "sess-b"},
		Evidence: ev,
		Bindings: []Binding{{RecipeID: "rcp_auto"}},
		Existing: []*Recipe{ownedByOther, userRecipe},
		Now:      testNow,
	}
	plan := SelectCapture(in)
	if plan.Action != CaptureEvolve || plan.RecipeID != "rcp_auto" {
		t.Fatalf("bound auto plan = %+v, want evolve rcp_auto", plan)
	}
	if plan.Recipe.SourceSessionID != "sess-a" {
		t.Errorf("source session changed to %q, want sess-a", plan.Recipe.SourceSessionID)
	}

	// Session.BoundRecipeID is used when no binding snapshots are supplied.
	in.Bindings = nil
	in.Session.BoundRecipeID = "rcp_auto"
	if plan := SelectCapture(in); plan.Action != CaptureEvolve || plan.RecipeID != "rcp_auto" {
		t.Fatalf("BoundRecipeID plan = %+v, want evolve rcp_auto", plan)
	}

	// The newest binding wins.
	in.Session.BoundRecipeID = ""
	in.Bindings = []Binding{{RecipeID: "rcp_user"}, {RecipeID: "rcp_auto"}}
	if plan := SelectCapture(in); plan.Action != CaptureEvolve || plan.RecipeID != "rcp_auto" {
		t.Fatalf("newest binding plan = %+v, want evolve rcp_auto", plan)
	}
	in.Bindings = []Binding{{RecipeID: "rcp_auto"}, {RecipeID: "rcp_user"}}
	if plan := SelectCapture(in); plan.Action != CaptureSkip || plan.Reason != ReasonBoundRecipe {
		t.Fatalf("newest user binding plan = %+v, want skip bound_recipe", plan)
	}

	// A bound auto recipe takes precedence over an owned auto recipe.
	owned := captureExisting("rcp_owned", "Owned", SourceAuto, "sess-b")
	in.Session.ID = "sess-b"
	in.Bindings = []Binding{{RecipeID: "rcp_auto"}}
	in.Existing = []*Recipe{owned, ownedByOther}
	if plan := SelectCapture(in); plan.Action != CaptureEvolve || plan.RecipeID != "rcp_auto" {
		t.Fatalf("bound-vs-owned plan = %+v, want evolve bound rcp_auto", plan)
	}
}

func TestSelectCaptureOwnedSelectionDeterministic(t *testing.T) {
	ev := captureEvidence()
	ev.ProjectName = "Owned"
	older := captureExisting("rcp_z", "Old", SourceAuto, "sess-1")
	older.CreatedAt = testNow.Add(-2 * time.Hour)
	newer := captureExisting("rcp_a", "New", SourceAuto, "sess-1")
	newer.CreatedAt = testNow.Add(-time.Hour)
	in := CaptureInput{
		Session:  CaptureSession{ID: "sess-1"},
		Evidence: ev,
		Existing: []*Recipe{newer, older},
		Now:      testNow,
	}
	if plan := SelectCapture(in); plan.Action != CaptureEvolve || plan.RecipeID != "rcp_z" {
		t.Fatalf("owned selection = %+v, want oldest rcp_z", plan)
	}
	older.CreatedAt = newer.CreatedAt
	in.Existing = []*Recipe{newer, older}
	if plan := SelectCapture(in); plan.Action != CaptureEvolve || plan.RecipeID != "rcp_a" {
		t.Fatalf("owned tie selection = %+v, want lower ID rcp_a", plan)
	}
}

func TestApplyCapturePersistsOneRecipePerSourceSession(t *testing.T) {
	store, path := newTestStore(t)
	now := testNow
	setClock(store, &now)
	ev := Evidence{
		Prompts:      []string{"Fix the bug concisely."},
		Commands:     []string{"go test ./..."},
		ChangedFiles: []string{"a.go"},
		ProjectName:  "Acme",
	}
	plan := SelectCapture(CaptureInput{
		Session:  CaptureSession{ID: "sess-1"},
		Evidence: ev,
		Project:  Project{Directory: "/work/acme"},
		Existing: store.List(),
		Now:      now,
	})
	created, err := ApplyCapture(store, plan)
	if err != nil {
		t.Fatalf("ApplyCapture create: %v", err)
	}
	if created == nil || created.Source != SourceAuto || created.SourceSessionID != "sess-1" {
		t.Fatalf("created = %+v", created)
	}

	now = now.Add(time.Minute)
	more := ev
	more.Prompts = append(slices.Clone(ev.Prompts), "Plan first. Be concise.")
	more.Commands = append(slices.Clone(ev.Commands), "gofmt -w .")
	more.AutoApprove = true
	plan2 := SelectCapture(CaptureInput{
		Session:  CaptureSession{ID: "sess-1"},
		Evidence: more,
		Existing: store.List(),
		Now:      now,
	})
	if plan2.Action != CaptureEvolve || plan2.RecipeID != created.ID {
		t.Fatalf("second capture plan = %+v, want evolve %s", plan2, created.ID)
	}
	evolved, err := ApplyCapture(store, plan2)
	if err != nil {
		t.Fatalf("ApplyCapture evolve: %v", err)
	}
	if evolved.ID != created.ID {
		t.Errorf("evolved ID = %q, want %q", evolved.ID, created.ID)
	}
	if !strings.Contains(evolved.Habits, "Runs lint/format via gofmt.") || !evolved.Permissions.AutoApprove {
		t.Errorf("evolved recipe missing new evidence: %+v", evolved)
	}
	if !strings.Contains(evolved.Persona, "Plans before making changes.") {
		t.Errorf("evolved persona = %q", evolved.Persona)
	}
	list := store.List()
	if len(list) != 1 {
		t.Fatalf("store recipes = %d, want 1 (one recipe per source session)", len(list))
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := len(reloaded.List()); got != 1 {
		t.Fatalf("reloaded recipes = %d, want 1", got)
	}
}

func TestApplyCaptureErrorsAndSkips(t *testing.T) {
	store, path := newTestStore(t)
	if _, err := ApplyCapture(nil, CapturePlan{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store = %v, want ErrInvalid", err)
	}
	if got, err := ApplyCapture(store, CapturePlan{Action: CaptureSkip, Reason: ReasonChildSession}); err != nil || got != nil {
		t.Fatalf("skip = %v, %v; want nil, nil", got, err)
	}
	if _, err := ApplyCapture(store, CapturePlan{Action: CaptureCreate}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("create without recipe = %v, want ErrInvalid", err)
	}
	if _, err := ApplyCapture(store, CapturePlan{Action: CaptureEvolve, Recipe: &Recipe{Name: "No ID"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("evolve without ID = %v, want ErrInvalid", err)
	}
	if _, err := ApplyCapture(store, CapturePlan{Action: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown action = %v, want ErrInvalid", err)
	}
	if _, err := NewStore(path); err != nil {
		t.Fatalf("store path invalid: %v", err)
	}
	if _, err := ApplyCapture(store, CapturePlan{}); err != nil {
		t.Fatalf("empty action apply: %v", err)
	}
}
