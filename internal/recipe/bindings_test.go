package recipe

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func bindingRecipe(id, name string) Recipe {
	return Recipe{
		ID:          id,
		Name:        name,
		NameSource:  NameSourceUser,
		Project:     Project{Directory: "/work/acme"},
		Permissions: Permissions{AutoApprove: true},
		Persona:     "- Prefers concise responses.",
		Source:      SourceUser,
	}
}

func newTestBindingStore(t *testing.T) (*BindingStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "recipe-bindings.json")
	s, err := NewBindingStore(path)
	if err != nil {
		t.Fatalf("NewBindingStore: %v", err)
	}
	return s, path
}

func TestBindingStoreSnapshotAndSystem(t *testing.T) {
	s, path := newTestBindingStore(t)
	now := testNow
	s.now = func() time.Time { return now }

	recipe := bindingRecipe("rcp_recipe1", "Focused")
	expectedNorm, err := Normalize(recipe)
	if err != nil {
		t.Fatal(err)
	}
	expectedSystem := multiline(RecipeSystemPrompt(&expectedNorm), MaxBindingSystemLen)

	b, err := s.Set("sess-1", recipe)
	if err != nil {
		t.Fatalf("Set: %v", err)
	}
	if b.RecipeID != "rcp_recipe1" || b.Name != "Focused" || !b.AppliedAt.Equal(testNow) {
		t.Errorf("binding snapshot = %+v", b)
	}
	if b.System != expectedSystem {
		t.Errorf("binding system snapshot differs from RecipeSystemPrompt:\n got: %q\nwant: %q", b.System, expectedSystem)
	}
	if !strings.Contains(b.System, "## Workspace Recipe: Focused") || !strings.Contains(b.System, "Permissions: auto-approve") {
		t.Errorf("system snapshot missing content: %q", b.System)
	}
	if got := s.SystemForSession("sess-1"); got != expectedSystem {
		t.Errorf("SystemForSession = %q, want %q", got, expectedSystem)
	}
	if got := s.ForSession("sess-1"); len(got) != 1 || got[0] != b {
		t.Errorf("ForSession = %+v", got)
	}
	list := s.List()
	if len(list) != 1 || list[0].SessionID != "sess-1" || len(list[0].Bindings) != 1 || list[0].Bindings[0] != b {
		t.Errorf("List = %+v", list)
	}

	// Editing the recipe does not change the applied session's snapshot.
	edited := recipe
	edited.Name = "Changed Later"
	edited.Persona = "- Changed preference."
	if got := s.SystemForSession("sess-1"); got != expectedSystem {
		t.Errorf("snapshot changed after recipe edit: %q", got)
	}

	// Re-applying the same recipe refreshes the snapshot in place.
	now = now.Add(time.Minute)
	refreshed, err := s.Set("sess-1", edited)
	if err != nil {
		t.Fatalf("Set refreshed: %v", err)
	}
	if refreshed.AppliedAt.Equal(b.AppliedAt) || !refreshed.AppliedAt.Equal(now) {
		t.Errorf("refreshed appliedAt = %v, want %v", refreshed.AppliedAt, now)
	}
	if !strings.Contains(refreshed.System, "## Workspace Recipe: Changed Later") ||
		!strings.Contains(refreshed.System, "- Changed preference.") {
		t.Errorf("refreshed system = %q", refreshed.System)
	}
	if got := s.ForSession("sess-1"); len(got) != 1 || got[0] != refreshed {
		t.Errorf("re-set created a second entry: %+v", got)
	}
	if got := s.SystemForSession("sess-1"); got != refreshed.System {
		t.Errorf("SystemForSession after refresh = %q", got)
	}

	if s.SystemForSession("sess-unknown") != "" {
		t.Error("unknown session returned a system prompt")
	}
	if got := s.ForSession("sess-unknown"); len(got) != 0 {
		t.Errorf("ForSession unknown = %+v", got)
	}
	if err := s.Clear("sess-unknown"); err != nil {
		t.Fatalf("Clear unknown: %v", err)
	}
	if err := s.Clear("sess-1"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if got := s.SystemForSession("sess-1"); got != "" {
		t.Errorf("SystemForSession after Clear = %q", got)
	}
	if got := s.List(); len(got) != 0 {
		t.Errorf("List after Clear = %+v", got)
	}

	if _, err := s.Set("  ", recipe); !errors.Is(err, ErrInvalid) {
		t.Errorf("Set blank session = %v, want ErrInvalid", err)
	}
	if err := s.Clear(""); !errors.Is(err, ErrInvalid) {
		t.Errorf("Clear blank session = %v, want ErrInvalid", err)
	}
	if _, err := s.Set("sess-1", Recipe{Name: "No ID"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Set recipe without ID = %v, want ErrInvalid", err)
	}
	badName := recipe
	badName.Name = "https://example.com/x"
	if _, err := s.Set("sess-1", badName); !errors.Is(err, ErrInvalid) {
		t.Errorf("Set URL-named recipe = %v, want ErrInvalid", err)
	}

	// Persisted file exists, is valid JSON, and keeps the version.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read binding file: %v", err)
	}
	var decoded struct {
		Version  int                  `json:"version"`
		Sessions map[string][]Binding `json:"sessions"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("binding file JSON: %v", err)
	}
	if decoded.Version != storeVersion {
		t.Errorf("file version = %d, want %d", decoded.Version, storeVersion)
	}
}

func TestBindingStoreLimit(t *testing.T) {
	s, _ := newTestBindingStore(t)
	now := testNow
	s.now = func() time.Time { return now }

	r1 := bindingRecipe("rcp_1", "One")
	r2 := bindingRecipe("rcp_2", "Two")
	r3 := bindingRecipe("rcp_3", "Three")

	first, err := s.Set("sess-1", r1)
	if err != nil {
		t.Fatalf("Set r1: %v", err)
	}
	now = now.Add(time.Minute)
	second, err := s.Set("sess-1", r2)
	if err != nil {
		t.Fatalf("Set r2: %v", err)
	}
	now = now.Add(time.Minute)
	third, err := s.Set("sess-1", r3)
	if !errors.Is(err, ErrBindingLimit) {
		t.Fatalf("third binding = %v, want ErrBindingLimit", err)
	}
	if third != (Binding{}) {
		t.Errorf("failed Set returned binding: %+v", third)
	}
	list := s.ForSession("sess-1")
	if len(list) != 2 || list[0].RecipeID != "rcp_1" || list[1].RecipeID != "rcp_2" {
		t.Fatalf("bindings after rejected third = %+v", list)
	}
	if got := s.SystemForSession("sess-1"); got != second.System {
		t.Errorf("SystemForSession = newest r2 system? got %q", got)
	}

	// Re-setting an existing recipe replaces it and moves it to newest.
	now = now.Add(time.Minute)
	updatedFirst, err := s.Set("sess-1", r1)
	if err != nil {
		t.Fatalf("refresh r1 at limit: %v", err)
	}
	list = s.ForSession("sess-1")
	if len(list) != 2 || list[0].RecipeID != "rcp_2" || list[1].RecipeID != "rcp_1" {
		t.Fatalf("bindings after refresh = %+v", list)
	}
	if got := s.SystemForSession("sess-1"); got != updatedFirst.System {
		t.Errorf("SystemForSession should follow refreshed newest r1")
	}
	if !updatedFirst.AppliedAt.Equal(now) || !updatedFirst.AppliedAt.After(first.AppliedAt) {
		t.Errorf("refreshed appliedAt = %v", updatedFirst.AppliedAt)
	}
	if _, err := s.Set("sess-1", r3); !errors.Is(err, ErrBindingLimit) {
		t.Fatalf("third after refresh = %v, want ErrBindingLimit", err)
	}

	// Limits are per session.
	if _, err := s.Set("sess-2", r3); err != nil {
		t.Fatalf("Set r3 on sess-2: %v", err)
	}
	if err := s.Clear("sess-1"); err != nil {
		t.Fatalf("Clear sess-1: %v", err)
	}
	if _, err := s.Set("sess-1", r3); err != nil {
		t.Fatalf("Set r3 after Clear: %v", err)
	}
	if got := s.ForSession("sess-2"); len(got) != 1 || got[0].RecipeID != "rcp_3" {
		t.Errorf("Clear affected other session: %+v", got)
	}
}

func TestBindingStorePersistsAndNormalizesOnLoad(t *testing.T) {
	s, path := newTestBindingStore(t)
	now := testNow
	s.now = func() time.Time { return now }

	b1, err := s.Set("sess-b", bindingRecipe("rcp_1", "One"))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	b2, err := s.Set("sess-b", bindingRecipe("rcp_2", "Two"))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	b3, err := s.Set("sess-a", bindingRecipe("rcp_3", "Three"))
	if err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewBindingStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	list := reloaded.List()
	if len(list) != 2 || list[0].SessionID != "sess-a" || list[1].SessionID != "sess-b" {
		t.Fatalf("reloaded list = %+v", list)
	}
	if !reflect.DeepEqual(list[0].Bindings, []Binding{b3}) {
		t.Errorf("sess-a bindings = %+v", list[0].Bindings)
	}
	if !reflect.DeepEqual(list[1].Bindings, []Binding{b1, b2}) {
		t.Errorf("sess-b bindings = %+v, want b1 then b2", list[1].Bindings)
	}
	if got := reloaded.SystemForSession("sess-b"); got != b2.System {
		t.Errorf("reloaded SystemForSession = %q, want newest b2", got)
	}

	// Hand-edited file with malformed entries and too many bindings.
	rawValid := func(id, name string, at time.Time) Binding {
		return Binding{RecipeID: id, Name: name, System: "system " + id, AppliedAt: at}
	}
	sessions := map[string]any{
		"sess-cap": []any{
			rawValid("rcp_1", "One", testNow),
			rawValid("rcp_2", "Two", testNow.Add(time.Minute)),
			rawValid("rcp_3", "Three", testNow.Add(2*time.Minute)),
		},
		"sess-dup": []any{
			rawValid("rcp_1", "Old Name", testNow),
			rawValid("rcp_1", "New Name", testNow.Add(time.Minute)),
		},
		"sess-invalid": []any{
			rawValid("bad id", "Bad ID", testNow),
			rawValid("rcp_4", "https://example.com/x", testNow),
			rawValid("rcp_5", "Zero Time", time.Time{}),
			rawValid("rcp_bad_time", "Zero Time 2", time.Time{}),
		},
		"   ": []any{rawValid("rcp_7", "Blank Session", testNow)},
		"sess-clamp": []any{
			rawValid("rcp_8", strings.Repeat("n", MaxNameLen+10), testNow),
			Binding{RecipeID: "rcp_9", Name: "Long System", System: strings.Repeat("s", MaxBindingSystemLen+10), AppliedAt: testNow},
		},
	}
	content := mustJSON(t, map[string]any{"version": 1, "sessions": sessions})
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	normalized, err := NewBindingStore(path)
	if err != nil {
		t.Fatalf("load normalized: %v", err)
	}

	capList := normalized.ForSession("sess-cap")
	if len(capList) != 2 || capList[0].RecipeID != "rcp_2" || capList[1].RecipeID != "rcp_3" {
		t.Errorf("sess-cap = %+v, want newest two rcp_2, rcp_3", capList)
	}
	dupList := normalized.ForSession("sess-dup")
	if len(dupList) != 1 || dupList[0].Name != "New Name" || !dupList[0].AppliedAt.Equal(testNow.Add(time.Minute)) {
		t.Errorf("sess-dup = %+v, want newest snapshot only", dupList)
	}
	if got := normalized.ForSession("sess-invalid"); len(got) != 0 {
		t.Errorf("sess-invalid = %+v, want dropped", got)
	}
	for _, entry := range normalized.List() {
		if strings.TrimSpace(entry.SessionID) == "" {
			t.Errorf("blank session kept: %+v", entry)
		}
	}
	clampList := normalized.ForSession("sess-clamp")
	if len(clampList) != 2 {
		t.Fatalf("sess-clamp = %+v, want 2", clampList)
	}
	if got := len([]rune(clampList[0].Name)); got != MaxNameLen {
		t.Errorf("clamped binding name runes = %d, want %d", got, MaxNameLen)
	}
	if clampList[1].Name != "Long System" {
		t.Errorf("second clamped binding name = %q", clampList[1].Name)
	}
	if got := len([]rune(clampList[1].System)); got != MaxBindingSystemLen {
		t.Errorf("clamped system runes = %d, want %d", got, MaxBindingSystemLen)
	}

	// Corrupt or unsupported files fail construction.
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		content string
		wantErr error
	}{
		"corrupt":   {`{"version":1,"sessions":`, nil},
		"array":     {`[]`, ErrInvalid},
		"version 9": {`{"version":9,"sessions":{}}`, ErrUnsupportedVersion},
	} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := NewBindingStore(p)
		if err == nil {
			t.Fatalf("%s accepted", name)
		}
		if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s error = %v, want %v", name, err, tc.wantErr)
		}
	}
	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := NewBindingStore(emptyPath); err != nil || len(s.List()) != 0 {
		t.Fatalf("empty bindings file: %v, %v", s, err)
	}
	if _, err := NewBindingStore(" "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank binding path = %v, want ErrInvalid", err)
	}
}

func TestBindingStoreCrossInstanceAndCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recipe-bindings.json")
	a, err := NewBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}
	ba, err := a.Set("sess-1", bindingRecipe("rcp_1", "One"))
	if err != nil {
		t.Fatalf("a.Set: %v", err)
	}
	bb, err := b.Set("sess-2", bindingRecipe("rcp_2", "Two"))
	if err != nil {
		t.Fatalf("b.Set: %v", err)
	}
	fresh, err := NewBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}
	list := fresh.List()
	if len(list) != 2 {
		t.Fatalf("fresh sessions = %d, want 2", len(list))
	}
	if fresh.SystemForSession("sess-1") != ba.System || fresh.SystemForSession("sess-2") != bb.System {
		t.Error("cross-instance bindings lost or system snapshot mismatch")
	}

	// Clear from a stale instance removes only that session and keeps the other.
	if err := a.Clear("sess-1"); err != nil {
		t.Fatalf("a.Clear: %v", err)
	}
	fresh, err = NewBindingStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fresh.ForSession("sess-1"); len(got) != 0 {
		t.Errorf("cleared session still present: %+v", got)
	}
	if got := fresh.ForSession("sess-2"); len(got) != 1 || got[0].RecipeID != "rcp_2" {
		t.Errorf("other session lost on clear: %+v", got)
	}

	// Corruption appearing after open aborts the write and leaves the file intact.
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Set("sess-3", bindingRecipe("rcp_3", "Three")); err == nil {
		t.Fatal("Set succeeded over corrupt binding file")
	}
	if data, _ := os.ReadFile(path); string(data) != "{broken" {
		t.Fatalf("corrupt binding file overwritten: %q", data)
	}
}

func TestBindingStoreDefaultPath(t *testing.T) {
	home := t.TempDir()
	want := filepath.Join(home, ".san", "recipe-bindings.json")
	if got := BindingStorePath(home); got != want {
		t.Fatalf("BindingStorePath = %q, want %q", got, want)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s, err := NewDefaultBindingStore()
	if err != nil {
		t.Fatalf("NewDefaultBindingStore: %v", err)
	}
	if s.Path() != want {
		t.Fatalf("default binding store path = %q, want %q", s.Path(), want)
	}
	if _, err := s.Set("sess-1", bindingRecipe("rcp_1", "One")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("default binding file missing: %v", err)
	}
}
