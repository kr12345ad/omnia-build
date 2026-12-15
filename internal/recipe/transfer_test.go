package recipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func transferRecipe(name string) Recipe {
	created := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return Recipe{
		ID:            "rcp_export",
		Name:          name,
		NameSource:    NameSourceUser,
		CreatedAt:     created,
		UpdatedAt:     created.Add(time.Hour),
		Project:       Project{Directory: "/work/acme"},
		Mode:          "default",
		Agent:         "build",
		Model:         Model{ProviderID: "openai", ModelID: "gpt-5"},
		Permissions:   Permissions{AutoApprove: true, Scopes: []string{"bash"}},
		Skills:        []string{"go"},
		Layout:        Layout{Panels: []string{"chat"}},
		PinnedContext: []string{"AGENTS.md"},
		Persona:       "- Prefers concise responses.",
		Notes:         "notes",
		Source:        SourceUser,
	}
}

func TestExportImportSingleRecipe(t *testing.T) {
	r := transferRecipe("Export Sample")
	norm, err := Normalize(r)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ExportRecipe(r)
	if err != nil {
		t.Fatalf("ExportRecipe: %v", err)
	}
	var decoded Recipe
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("exported JSON: %v", err)
	}
	if !reflect.DeepEqual(decoded, norm) {
		t.Errorf("export round-trip = %+v, want %+v", decoded, norm)
	}
	parsed, err := ImportJSON(data)
	if err != nil {
		t.Fatalf("ImportJSON: %v", err)
	}
	if len(parsed) != 1 || !reflect.DeepEqual(parsed[0], norm) {
		t.Errorf("ImportJSON = %+v, want %+v", parsed, norm)
	}

	store, path := newTestStore(t)
	now := testNow
	setClock(store, &now)
	res, err := store.Import(data)
	if err != nil {
		t.Fatalf("Store.Import: %v", err)
	}
	if len(res.Recipes) != 1 || res.Renamed != 0 {
		t.Fatalf("import result = %+v", res)
	}
	imported := res.Recipes[0]
	if imported.ID == norm.ID || !strings.HasPrefix(imported.ID, "rcp_") {
		t.Errorf("imported ID = %q, want fresh generated ID", imported.ID)
	}
	if imported.Name != "Export Sample" || imported.Source != SourceImported || imported.SourceSessionID != "" {
		t.Errorf("imported metadata = name %q source %q session %q", imported.Name, imported.Source, imported.SourceSessionID)
	}
	if !imported.CreatedAt.Equal(norm.CreatedAt) || !imported.UpdatedAt.Equal(testNow) {
		t.Errorf("imported timestamps = %v/%v, want %v/%v", imported.CreatedAt, imported.UpdatedAt, norm.CreatedAt, testNow)
	}
	if imported.Persona != norm.Persona || imported.Permissions.AutoApprove != norm.Permissions.AutoApprove {
		t.Errorf("imported content changed: %+v", imported)
	}
	if got, ok := store.Get(imported.ID); !ok || !reflect.DeepEqual(*got, imported) {
		t.Errorf("store.Get(imported) = %+v, %v", got, ok)
	}

	// Importing the same file again renames the collision.
	now = now.Add(time.Minute)
	res2, err := store.Import(data)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if res2.Renamed != 1 || res2.Recipes[0].Name != "Export Sample 2" {
		t.Errorf("second import = %+v, want renamed Export Sample 2", res2)
	}
	if res2.Recipes[0].ID == imported.ID {
		t.Error("second import reused recipe ID")
	}
	if got := len(store.List()); got != 2 {
		t.Errorf("store count = %d, want 2", got)
	}
	reloaded, err := NewStore(path)
	if err != nil || len(reloaded.List()) != 2 {
		t.Fatalf("reloaded store: %v, count %d", err, len(reloaded.List()))
	}

	// Imported auto recipes lose local session provenance and can never satisfy
	// the one-recipe-per-source-session invariant.
	auto := transferRecipe("Auto Export")
	auto.Source = SourceAuto
	auto.SourceSessionID = "sess-1"
	auto.NameSource = NameSourceAuto
	auto.Frozen = true
	autoData, err := ExportRecipe(auto)
	if err != nil {
		t.Fatalf("ExportRecipe auto: %v", err)
	}
	fresh, _ := newTestStore(t)
	setClock(fresh, &now)
	autoRes, err := fresh.Import(autoData)
	if err != nil {
		t.Fatalf("Import auto: %v", err)
	}
	gotAuto := autoRes.Recipes[0]
	if gotAuto.Source != SourceImported || gotAuto.SourceSessionID != "" || !gotAuto.Frozen {
		t.Errorf("imported auto provenance = %+v", gotAuto)
	}
	if _, err := fresh.Create(Recipe{Name: "Local Auto", Source: SourceAuto, SourceSessionID: "sess-1"}); err != nil {
		t.Fatalf("Create auto after import = %v", err)
	}

	// A future created timestamp is clamped to import time.
	future := transferRecipe("Future")
	future.CreatedAt = testNow.Add(time.Hour)
	future.UpdatedAt = testNow.Add(2 * time.Hour)
	futureData, err := ExportRecipe(future)
	if err != nil {
		t.Fatal(err)
	}
	futureStore, _ := newTestStore(t)
	setClock(futureStore, &now)
	futureRes, err := futureStore.Import(futureData)
	if err != nil {
		t.Fatalf("Import future: %v", err)
	}
	if !futureRes.Recipes[0].CreatedAt.Equal(now) || !futureRes.Recipes[0].UpdatedAt.Equal(now) {
		t.Errorf("future timestamps = %v/%v, want both %v", futureRes.Recipes[0].CreatedAt, futureRes.Recipes[0].UpdatedAt, now)
	}
}

func TestExportImportPack(t *testing.T) {
	one := transferRecipe("Pack One")
	two := transferRecipe("Pack Two")
	data, err := ExportPack([]Recipe{one, two})
	if err != nil {
		t.Fatalf("ExportPack: %v", err)
	}
	var pack Pack
	if err := json.Unmarshal(data, &pack); err != nil {
		t.Fatalf("pack JSON: %v", err)
	}
	if pack.Version != ExportVersion || len(pack.Recipes) != 2 {
		t.Fatalf("pack = version %d len %d", pack.Version, len(pack.Recipes))
	}
	parsed, err := ImportJSON(data)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("ImportJSON pack = %d, %v", len(parsed), err)
	}

	store, _ := newTestStore(t)
	now := testNow
	setClock(store, &now)
	if _, err := store.Create(Recipe{Name: "pack one"}); err != nil {
		t.Fatal(err)
	}
	res, err := store.Import(data)
	if err != nil {
		t.Fatalf("Store.Import pack: %v", err)
	}
	if res.Renamed != 1 || len(res.Recipes) != 2 {
		t.Fatalf("pack import result = %+v", res)
	}
	if res.Recipes[0].Name != "Pack One 2" || res.Recipes[1].Name != "Pack Two" {
		t.Errorf("imported names = %q, %q", res.Recipes[0].Name, res.Recipes[1].Name)
	}
	if got := len(store.List()); got != 3 {
		t.Errorf("store count = %d, want 3", got)
	}

	// Duplicate names within one pack are also disambiguated.
	dupPack, err := ExportPack([]Recipe{transferRecipe("Dup"), transferRecipe("dup")})
	if err != nil {
		t.Fatal(err)
	}
	dupStore, _ := newTestStore(t)
	setClock(dupStore, &now)
	dupRes, err := dupStore.Import(dupPack)
	if err != nil {
		t.Fatalf("Import dup pack: %v", err)
	}
	if dupRes.Renamed != 1 || dupRes.Recipes[0].Name != "Dup" || dupRes.Recipes[1].Name != "dup 2" {
		t.Errorf("duplicate pack import = %+v", dupRes)
	}

	// Import beyond MaxRecipes is rejected atomically.
	limited, path := newTestStore(t)
	setClock(limited, &now)
	for i := range MaxRecipes - 1 {
		if _, err := limited.Create(Recipe{Name: fmt.Sprintf("Existing %03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := limited.Import(data); !errors.Is(err, ErrLimit) {
		t.Fatalf("Import over limit = %v, want ErrLimit", err)
	}
	if got := len(limited.List()); got != MaxRecipes-1 {
		t.Errorf("store count after failed import = %d, want %d", got, MaxRecipes-1)
	}
	if _, ok := limited.GetByName("Pack Two"); ok {
		t.Error("failed import partially added recipes")
	}
	reloaded, err := NewStore(path)
	if err != nil || len(reloaded.List()) != MaxRecipes-1 {
		t.Fatalf("reloaded after failed import: %v, count %d", err, len(reloaded.List()))
	}

	// One invalid entry rejects the entire pack.
	badPack := Pack{Version: ExportVersion, Recipes: []Recipe{transferRecipe("Valid Entry"), {Name: "https://example.com/x"}}}
	badData := mustJSON(t, badPack)
	if _, err := limited.Import([]byte(badData)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Import invalid pack = %v, want ErrInvalid", err)
	}
	if _, ok := limited.GetByName("Valid Entry"); ok {
		t.Error("invalid pack partially imported")
	}
}

func TestImportJSONErrors(t *testing.T) {
	valid := mustJSON(t, transferRecipe("Valid"))
	oversizedEntry := `{"name":"X","pad":"` + strings.Repeat("a", MaxRecipeJSONBytes) + `"}`
	manyEntries := make([]string, MaxPackRecipes+1)
	for i := range manyEntries {
		manyEntries[i] = valid
	}
	cases := map[string]struct {
		input string
		want  error
	}{
		"empty":                 {"", ErrInvalid},
		"whitespace":            {" \n\t", ErrInvalid},
		"malformed":             {"{", ErrInvalid},
		"array":                 {"[]", ErrInvalid},
		"string":                {`"x"`, ErrInvalid},
		"null":                  {"null", ErrInvalid},
		"trailing junk":         {valid + " trailing", ErrInvalid},
		"missing name":          {`{"id":"rcp_1"}`, ErrInvalid},
		"url name":              {`{"name":"https://example.com/x"}`, ErrInvalid},
		"wrong type":            {`{"name":42}`, ErrInvalid},
		"pack no version":       {`{"recipes":[` + valid + `]}`, ErrUnsupportedVersion},
		"pack version 2":        {`{"version":2,"recipes":[` + valid + `]}`, ErrUnsupportedVersion},
		"pack version string":   {`{"version":"1","recipes":[` + valid + `]}`, ErrUnsupportedVersion},
		"pack empty":            {`{"version":1,"recipes":[]}`, ErrInvalid},
		"pack recipes object":   {`{"version":1,"recipes":{}}`, ErrInvalid},
		"pack bad entry":        {`{"version":1,"recipes":[{"name":"https://x"}]}`, ErrInvalid},
		"pack too many":         {`{"version":1,"recipes":[` + strings.Join(manyEntries, ",") + `]}`, ErrTooLarge},
		"single too large":      {`{"name":"X","pad":"` + strings.Repeat("a", MaxRecipeJSONBytes) + `"}`, ErrTooLarge},
		"pack entry too large":  {`{"version":1,"recipes":[` + oversizedEntry + `]}`, ErrTooLarge},
		"whole input too large": {`{"version":1,"recipes":[` + valid + `],"pad":"` + strings.Repeat("a", MaxPackBytes) + `"}`, ErrTooLarge},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ImportJSON([]byte(tc.input))
			if !errors.Is(err, tc.want) {
				t.Fatalf("ImportJSON = %v, want %v", err, tc.want)
			}
		})
	}
}

func bigPinned(name string) Recipe {
	r := transferRecipe(name)
	r.PinnedContext = nil
	for i := range MaxPinnedContext {
		item := fmt.Sprintf("%04d", i) + strings.Repeat("a", MaxPinnedContextItemLen)
		r.PinnedContext = append(r.PinnedContext, item)
	}
	return r
}

func TestExportCaps(t *testing.T) {
	if _, err := ExportRecipe(bigPinned("Too Big")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ExportRecipe oversized = %v, want ErrTooLarge", err)
	}
	if _, err := ExportRecipe(transferRecipe("https://example.com/x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ExportRecipe invalid = %v, want ErrInvalid", err)
	}
	if _, err := ExportPack(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ExportPack empty = %v, want ErrInvalid", err)
	}
	tooMany := make([]Recipe, MaxPackRecipes+1)
	for i := range tooMany {
		tooMany[i] = transferRecipe(fmt.Sprintf("R%02d", i))
	}
	if _, err := ExportPack(tooMany); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ExportPack too many = %v, want ErrTooLarge", err)
	}
	tooBig := make([]Recipe, MaxPackRecipes)
	for i := range tooBig {
		tooBig[i] = bigPinned(fmt.Sprintf("Big %02d", i))
	}
	if _, err := ExportPack(tooBig); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ExportPack oversized = %v, want ErrTooLarge", err)
	}
	if _, err := ExportPack([]Recipe{transferRecipe("Fine"), {Name: "../bad"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ExportPack with invalid recipe = %v, want ErrInvalid", err)
	}
}
