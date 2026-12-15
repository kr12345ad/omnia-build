package recipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "recipes.json")
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s, path
}

func setClock(s *Store, now *time.Time) {
	s.now = func() time.Time { return *now }
}

func TestStoreCRUD(t *testing.T) {
	s, path := newTestStore(t)
	now := testNow
	setClock(s, &now)

	alpha, err := s.Create(Recipe{Name: "Alpha", Persona: "Initial", Skills: []string{"go"}})
	if err != nil {
		t.Fatalf("Create alpha: %v", err)
	}
	if !strings.HasPrefix(alpha.ID, "rcp_") {
		t.Errorf("generated id = %q, want rcp_ prefix", alpha.ID)
	}
	if !alpha.CreatedAt.Equal(now) || !alpha.UpdatedAt.Equal(now) {
		t.Errorf("timestamps = %v/%v, want %v", alpha.CreatedAt, alpha.UpdatedAt, now)
	}
	if alpha.Source != SourceUser || alpha.NameSource != NameSourceUser {
		t.Errorf("defaults = %q/%q", alpha.Source, alpha.NameSource)
	}

	now = now.Add(time.Minute)
	beta, err := s.Create(Recipe{Name: "Beta"})
	if err != nil {
		t.Fatalf("Create beta: %v", err)
	}
	if beta.ID == alpha.ID {
		t.Fatal("generated duplicate id")
	}

	list := s.List()
	if len(list) != 2 || list[0].Name != "Beta" || list[1].Name != "Alpha" {
		t.Fatalf("List order = %+v, want Beta then Alpha", list)
	}

	// Returned copies are detached from store state.
	alpha.Name = "Mutated"
	if got, _ := s.Get(alpha.ID); got == nil || got.Name != "Alpha" {
		t.Fatalf("store aliased returned recipe: %+v", got)
	}
	alpha.Name = "Alpha"

	got, ok := s.Get(alpha.ID)
	if !ok || got.Name != "Alpha" || !reflect.DeepEqual(got.Skills, []string{"go"}) {
		t.Fatalf("Get(alpha) = %+v, %v", got, ok)
	}
	if _, ok := s.Get("rcp_missing"); ok {
		t.Fatal("Get missing returned ok")
	}
	if byName, ok := s.GetByName("  ALPHA "); !ok || byName.ID != alpha.ID {
		t.Fatalf("GetByName(alpha) = %+v, %v", byName, ok)
	}
	if _, ok := s.GetByName("  "); ok {
		t.Fatal("GetByName blank returned ok")
	}

	now = now.Add(time.Minute)
	updated, err := s.Update(Recipe{
		ID:         alpha.ID,
		Name:       "Alpha Renamed",
		NameSource: NameSourceAuto,
		Persona:    "Updated",
		Skills:     []string{"go", "test"},
	})
	if err != nil {
		t.Fatalf("Update alpha: %v", err)
	}
	if !updated.CreatedAt.Equal(alpha.CreatedAt) {
		t.Errorf("createdAt changed on update: %v -> %v", alpha.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.Equal(now) {
		t.Errorf("updatedAt = %v, want %v", updated.UpdatedAt, now)
	}
	if updated.Name != "Alpha Renamed" || updated.Persona != "Updated" {
		t.Errorf("updated fields = %+v", updated)
	}
	if updated.NameSource != NameSourceUser {
		t.Errorf("nameSource after rename via Update = %q, want user", updated.NameSource)
	}

	now = now.Add(time.Minute)
	renamed, err := s.Rename(alpha.ID, "  Alpha   Final ")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if renamed.Name != "Alpha Final" || renamed.NameSource != NameSourceUser || !renamed.UpdatedAt.Equal(now) {
		t.Errorf("renamed = %+v", renamed)
	}
	if _, err := s.Rename(alpha.ID, "https://example.com/x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Rename URL = %v, want ErrInvalid", err)
	}
	if got, _ := s.Get(alpha.ID); got.Name != "Alpha Final" {
		t.Fatalf("rejected rename changed name to %q", got.Name)
	}

	if err := s.Delete(beta.ID); err != nil {
		t.Fatalf("Delete beta: %v", err)
	}
	if _, ok := s.Get(beta.ID); ok {
		t.Fatal("deleted recipe still present")
	}
	if err := s.Delete(beta.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete again = %v, want ErrNotFound", err)
	}
	if _, err := s.Update(Recipe{ID: "rcp_missing", Name: "Ghost"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update missing = %v, want ErrNotFound", err)
	}
	if _, err := s.Rename("rcp_missing", "Ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rename missing = %v, want ErrNotFound", err)
	}

	if list := s.List(); len(list) != 1 || list[0].ID != alpha.ID {
		t.Fatalf("List after delete = %+v", list)
	}

	// Everything persisted atomically and reloads identically.
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("reload NewStore: %v", err)
	}
	after, ok := reloaded.Get(alpha.ID)
	if !ok || !reflect.DeepEqual(after, renamed) {
		t.Fatalf("reloaded = %+v, want %+v", after, renamed)
	}
}

func TestStoreUpdatePreservesProvenance(t *testing.T) {
	s, _ := newTestStore(t)
	now := testNow
	setClock(s, &now)

	created, err := s.Create(Recipe{
		Name:            "Auto Recipe",
		Source:          SourceAuto,
		SourceSessionID: "sess-1",
		Persona:         "First",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.NameSource != NameSourceAuto {
		t.Fatalf("auto nameSource = %q", created.NameSource)
	}

	now = now.Add(time.Minute)
	sameName, err := s.Update(Recipe{ID: created.ID, Name: "Auto Recipe", Persona: "Second"})
	if err != nil {
		t.Fatalf("Update same name: %v", err)
	}
	if sameName.NameSource != NameSourceAuto {
		t.Errorf("same-name update nameSource = %q, want auto", sameName.NameSource)
	}
	if sameName.Source != SourceAuto || sameName.SourceSessionID != "sess-1" {
		t.Errorf("provenance changed: source=%q session=%q", sameName.Source, sameName.SourceSessionID)
	}
	if !sameName.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("createdAt changed: %v -> %v", created.CreatedAt, sameName.CreatedAt)
	}

	now = now.Add(time.Minute)
	changed, err := s.Update(Recipe{
		ID:              created.ID,
		Name:            "Renamed Auto",
		Source:          SourceUser,
		SourceSessionID: "sess-other",
		CreatedAt:       time.Unix(1, 0),
	})
	if err != nil {
		t.Fatalf("Update changed: %v", err)
	}
	if changed.NameSource != NameSourceUser {
		t.Errorf("changed-name update nameSource = %q, want user", changed.NameSource)
	}
	if changed.Source != SourceAuto || changed.SourceSessionID != "sess-1" {
		t.Errorf("provenance overwritten: source=%q session=%q", changed.Source, changed.SourceSessionID)
	}
	if !changed.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("createdAt overwritten: %v", changed.CreatedAt)
	}
}

func TestStoreLimitsAndUniqueness(t *testing.T) {
	s, _ := newTestStore(t)

	if _, err := s.Create(Recipe{Name: "Alpha"}); err != nil {
		t.Fatalf("Create Alpha: %v", err)
	}
	if _, err := s.Create(Recipe{Name: " alpha "}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("case-insensitive duplicate name = %v, want ErrNameTaken", err)
	}
	if _, err := s.Create(Recipe{ID: "rcp_dup", Name: "One"}); err != nil {
		t.Fatalf("Create rcp_dup: %v", err)
	}
	if _, err := s.Create(Recipe{ID: "rcp_dup", Name: "Two"}); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("duplicate ID = %v, want ErrDuplicateID", err)
	}
	if _, err := s.Create(Recipe{ID: "bad id", Name: "Bad ID"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid ID = %v, want ErrInvalid", err)
	}
	if _, err := s.Create(Recipe{Name: "Auto One", Source: SourceAuto, SourceSessionID: "sess-x"}); err != nil {
		t.Fatalf("Create auto one: %v", err)
	}
	if _, err := s.Create(Recipe{Name: "Auto Two", Source: SourceAuto, SourceSessionID: "sess-x"}); !errors.Is(err, ErrSourceSessionTaken) {
		t.Fatalf("duplicate source session = %v, want ErrSourceSessionTaken", err)
	}

	two, _ := s.GetByName("One")
	if _, err := s.Rename(two.ID, "ALPHA"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("Rename collision = %v, want ErrNameTaken", err)
	}
	if _, err := s.Update(Recipe{ID: two.ID, Name: "alpha"}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("Update collision = %v, want ErrNameTaken", err)
	}

	limited, _ := newTestStore(t)
	for i := range MaxRecipes {
		if _, err := limited.Create(Recipe{Name: fmt.Sprintf("Recipe %03d", i)}); err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
	}
	if len(limited.List()) != MaxRecipes {
		t.Fatalf("list len = %d, want %d", len(limited.List()), MaxRecipes)
	}
	if _, err := limited.Create(Recipe{Name: "Overflow"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("create over limit = %v, want ErrLimit", err)
	}
	first := limited.List()[0]
	if err := limited.Delete(first.ID); err != nil {
		t.Fatalf("delete at limit: %v", err)
	}
	if _, err := limited.Create(Recipe{Name: "Fits"}); err != nil {
		t.Fatalf("create after delete: %v", err)
	}
}

func TestStoreNormalizesAndRejectsMalformedEntriesOnLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recipes.json")
	longPersona := strings.Repeat("p", MaxPersonaLen+100)
	longName := strings.Repeat("n", MaxNameLen+10)
	var skills []string
	for i := range MaxSkills + 5 {
		skills = append(skills, fmt.Sprintf("skill-%d", i))
	}
	entries := []string{
		mustJSON(t, map[string]any{
			"id": "rcp_valid", "name": "  " + longName + "  ",
			"source": "user", "nameSource": "user",
			"persona":   longPersona,
			"skills":    skills,
			"createdAt": "2026-12-14T10:00:00Z", "updatedAt": "2026-12-14T11:00:00Z",
		}),
		mustJSON(t, map[string]any{"id": "rcp_defaults", "name": "Defaults"}),
		mustJSON(t, map[string]any{
			"id": "rcp_url", "name": "https://example.com/x",
		}),
		mustJSON(t, map[string]any{"id": "rcp_path", "name": "../escape"}),
		`{"id":"rcp_badjson","name":42}`,
		mustJSON(t, map[string]any{"id": "rcp_missing_name"}),
		mustJSON(t, map[string]any{"id": "rcp_badsource", "name": "Bad source", "source": "magic"}),
		mustJSON(t, map[string]any{"id": "rcp_nosess", "name": "No session", "source": "auto"}),
		mustJSON(t, map[string]any{
			"id": "rcp_badtime", "name": "Bad time",
			"createdAt": "2026-12-14T11:00:00Z", "updatedAt": "2026-12-14T10:00:00Z",
		}),
		mustJSON(t, map[string]any{"id": "rcp_dup_sess", "name": "Session A", "source": "auto", "sourceSessionId": "sess-x"}),
		mustJSON(t, map[string]any{"id": "rcp_dup_sess2", "name": "Session B", "source": "auto", "sourceSessionId": "sess-x"}),
		mustJSON(t, map[string]any{"id": "rcp_valid", "name": "Duplicate ID"}),
		`{"id":"rcp_missing_id"}`,
		`"not an object"`,
	}
	content := `{"version":1,"recipes":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	list := s.List()
	if len(list) != 3 {
		t.Fatalf("accepted recipes = %d (%v), want 3", len(list), recipeNames(list))
	}
	valid, ok := s.Get("rcp_valid")
	if !ok {
		t.Fatal("rcp_valid rejected")
	}
	if got := len([]rune(valid.Name)); got != MaxNameLen {
		t.Errorf("loaded name runes = %d, want %d", got, MaxNameLen)
	}
	if got := len([]rune(valid.Persona)); got != MaxPersonaLen {
		t.Errorf("loaded persona runes = %d, want %d", got, MaxPersonaLen)
	}
	if len(valid.Skills) != MaxSkills {
		t.Errorf("loaded skills = %d, want %d", len(valid.Skills), MaxSkills)
	}
	if !valid.UpdatedAt.Equal(time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("loaded updatedAt = %v", valid.UpdatedAt)
	}
	defaults, ok := s.Get("rcp_defaults")
	if !ok || defaults.Source != SourceUser || defaults.NameSource != NameSourceUser {
		t.Errorf("rcp_defaults = %+v, %v", defaults, ok)
	}
	for _, bad := range []string{"rcp_url", "rcp_path", "rcp_badjson", "rcp_missing_name", "rcp_badsource",
		"rcp_nosess", "rcp_badtime", "rcp_dup_sess2", "rcp_missing_id"} {
		if _, ok := s.Get(bad); ok {
			t.Errorf("malformed entry %s was accepted", bad)
		}
	}
	if _, ok := s.Get("rcp_dup_sess"); !ok {
		t.Error("first duplicate-source-session entry should be kept")
	}

	// A mutation rewrites the cleaned set, dropping rejected entries.
	if _, err := s.Create(Recipe{Name: "Fresh"}); err != nil {
		t.Fatalf("Create after load: %v", err)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := len(reloaded.List()); got != 4 {
		t.Fatalf("persisted recipes = %d, want 4", got)
	}
}

func TestStoreLoadCapsAtMaxRecipes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recipes.json")
	var entries []string
	for i := range MaxRecipes + 5 {
		entries = append(entries, mustJSON(t, map[string]any{
			"id":   fmt.Sprintf("rcp_%03d", i),
			"name": fmt.Sprintf("Recipe %03d", i),
		}))
	}
	content := `{"version":1,"recipes":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if got := len(s.List()); got != MaxRecipes {
		t.Fatalf("loaded recipes = %d, want %d", got, MaxRecipes)
	}
	if _, ok := s.Get(fmt.Sprintf("rcp_%03d", MaxRecipes)); ok {
		t.Fatal("recipe beyond limit was loaded")
	}
	if _, err := s.Create(Recipe{Name: "Overflow"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("Create at loaded limit = %v, want ErrLimit", err)
	}
}

func TestStoreCorruptAndVersionErrors(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct {
		content string
		wantErr error
	}{
		"corrupt json": {`{"version":1,"recipes":[`, nil},
		"array":        {`[]`, ErrInvalid},
		"null":         {`null`, ErrInvalid},
		"version 2":    {`{"version":2,"recipes":[]}`, ErrUnsupportedVersion},
		"recipes type": {`{"version":1,"recipes":"bad"}`, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := NewStore(path)
			if err == nil {
				t.Fatal("NewStore accepted malformed top-level file")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}

	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(empty)
	if err != nil || len(s.List()) != 0 {
		t.Fatalf("empty file: store=%v err=%v", s, err)
	}
	missing, err := NewStore(filepath.Join(dir, "missing.json"))
	if err != nil || len(missing.List()) != 0 {
		t.Fatalf("missing file: store=%v err=%v", missing, err)
	}
	if _, err := NewStore("  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank path = %v, want ErrInvalid", err)
	}

	// Corruption appearing after open aborts the mutation and leaves the file intact.
	if err := os.WriteFile(empty, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Recipe{Name: "Should Fail"}); err == nil {
		t.Fatal("Create succeeded over corrupt file")
	}
	if data, _ := os.ReadFile(empty); string(data) != "{broken" {
		t.Fatalf("corrupt file was overwritten: %q", data)
	}
}

func TestStoreReadModifyWriteAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recipes.json")
	a, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	one, err := a.Create(Recipe{Name: "One"})
	if err != nil {
		t.Fatalf("a.Create: %v", err)
	}
	two, err := b.Create(Recipe{Name: "Two"})
	if err != nil {
		t.Fatalf("b.Create: %v", err)
	}
	if _, err := b.Update(Recipe{ID: one.ID, Name: "One Updated"}); err != nil {
		t.Fatalf("b.Update: %v", err)
	}
	fresh, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(fresh.List()); got != 2 {
		t.Fatalf("fresh store recipes = %d, want 2", got)
	}
	if oneAfter, ok := fresh.Get(one.ID); !ok || oneAfter.Name != "One Updated" {
		t.Fatalf("one after cross-instance update = %+v, %v", oneAfter, ok)
	}
	if _, ok := fresh.Get(two.ID); !ok {
		t.Fatal("two missing after cross-instance write")
	}
}

func TestStoreDefaultPath(t *testing.T) {
	home := t.TempDir()
	want := filepath.Join(home, ".san", "recipes.json")
	if got := StorePath(home); got != want {
		t.Fatalf("StorePath = %q, want %q", got, want)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s, err := NewDefaultStore()
	if err != nil {
		t.Fatalf("NewDefaultStore: %v", err)
	}
	if s.Path() != want {
		t.Fatalf("default store path = %q, want %q", s.Path(), want)
	}
	if _, err := s.Create(Recipe{Name: "Default"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("default store file missing: %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func recipeNames(list []*Recipe) []string {
	names := make([]string, 0, len(list))
	for _, r := range list {
		names = append(names, r.Name)
	}
	return names
}
