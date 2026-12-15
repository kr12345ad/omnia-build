package codeintel

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixtureDir = "testdata/fixture"

func fixturePath(name string) string {
	return filepath.Join(fixtureDir, name)
}

func findSymbol(syms []Symbol, file, name, receiver string) *Symbol {
	for i := range syms {
		s := &syms[i]
		if s.File == file && s.Name == name && s.Receiver == receiver {
			return s
		}
	}
	return nil
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copyTree: %v", err)
	}
}

func TestIndexDirSymbols(t *testing.T) {
	idx, err := IndexDir(fixtureDir)
	if err != nil {
		t.Fatalf("IndexDir: %v", err)
	}
	syms := idx.Symbols()

	// Files are sorted by display path, symbols stay in source order.
	wantFiles := []string{"callers.go", "extra.go", "extras.go", "service.go"}
	var gotFiles []string
	for _, s := range syms {
		if len(gotFiles) == 0 || gotFiles[len(gotFiles)-1] != s.File {
			gotFiles = append(gotFiles, s.File)
		}
	}
	if !reflect.DeepEqual(gotFiles, wantFiles) {
		t.Fatalf("indexed files = %v, want %v", gotFiles, wantFiles)
	}

	mapSym := findSymbol(syms, "service.go", "Map", "")
	if mapSym == nil {
		t.Fatal("Map symbol missing")
	}
	if mapSym.Kind != KindFunc || !mapSym.Exported {
		t.Errorf("Map kind/exported = %v/%v", mapSym.Kind, mapSym.Exported)
	}
	if mapSym.Doc != "Map applies fn to every item." {
		t.Errorf("Map doc = %q", mapSym.Doc)
	}
	if mapSym.Signature != "func Map[T any, U any](items []T, fn func(T) U) []U" {
		t.Errorf("Map signature = %q", mapSym.Signature)
	}
	if mapSym.StartLine != 45 || mapSym.EndLine != 51 {
		t.Errorf("Map lines = %d-%d, want 45-51", mapSym.StartLine, mapSym.EndLine)
	}
	if mapSym.Receiver != "" {
		t.Errorf("Map receiver = %q", mapSym.Receiver)
	}

	itemSym := findSymbol(syms, "service.go", "Item", "")
	if itemSym == nil {
		t.Fatal("Item symbol missing")
	}
	if itemSym.Kind != KindStruct || itemSym.Doc != "Item is a stored item with a nested anonymous struct field." {
		t.Errorf("Item = %+v", itemSym)
	}
	for _, want := range []string{"type Item struct {", "Details Details", "Meta struct {", "Owner string"} {
		if !strings.Contains(itemSym.Signature, want) {
			t.Errorf("Item signature missing %q:\n%s", want, itemSym.Signature)
		}
	}
	if strings.Contains(itemSym.Signature, "BODY_SECRET") {
		t.Errorf("Item signature leaked body: %q", itemSym.Signature)
	}

	storeSym := findSymbol(syms, "service.go", "Store", "")
	if storeSym == nil || storeSym.Kind != KindInterface {
		t.Fatalf("Store = %+v", storeSym)
	}
	if storeSym.Doc != "Store persists items." {
		t.Errorf("Store doc = %q", storeSym.Doc)
	}
	if !strings.Contains(storeSym.Signature, "Get(ctx context.Context, id string) (Item, error)") {
		t.Errorf("Store signature missing Get: %q", storeSym.Signature)
	}
	if strings.Contains(storeSym.Signature, "// Get loads") {
		t.Errorf("Store signature kept field doc comment: %q", storeSym.Signature)
	}

	setSym := findSymbol(syms, "service.go", "Set", "")
	if setSym == nil || setSym.Kind != KindType {
		t.Fatalf("Set = %+v", setSym)
	}
	if setSym.Signature != "type Set[T comparable] map[T]struct{}" {
		t.Errorf("Set signature = %q", setSym.Signature)
	}

	addSym := findSymbol(syms, "extras.go", "Add", "Set")
	if addSym == nil {
		t.Fatal("Set.Add method missing")
	}
	if addSym.Kind != KindMethod || addSym.Receiver != "Set" || !addSym.Exported {
		t.Errorf("Add = %+v", addSym)
	}
	if addSym.Signature != "func (s *Set[T]) Add(v T)" {
		t.Errorf("Add signature = %q", addSym.Signature)
	}
	if addSym.Doc != "Add inserts v into the set." {
		t.Errorf("Add doc = %q", addSym.Doc)
	}

	summaryItem := findSymbol(syms, "extras.go", "Summary", "Item")
	if summaryItem == nil || !summaryItem.Exported {
		t.Fatalf("Item.Summary = %+v", summaryItem)
	}
	summaryDetails := findSymbol(syms, "extras.go", "Summary", "Details")
	if summaryDetails == nil || !summaryDetails.Exported {
		t.Fatalf("Details.Summary = %+v", summaryDetails)
	}
	labelItem := findSymbol(syms, "extras.go", "label", "Item")
	if labelItem == nil || labelItem.Exported {
		t.Fatalf("Item.label = %+v", labelItem)
	}
	if labelItem.Doc != "label is unexported." {
		t.Errorf("label doc = %q", labelItem.Doc)
	}

	defaultLimit := findSymbol(syms, "service.go", "DefaultLimit", "")
	if defaultLimit == nil || defaultLimit.Kind != KindConst || !defaultLimit.Exported {
		t.Fatalf("DefaultLimit = %+v", defaultLimit)
	}
	if defaultLimit.Doc != "DefaultLimit is the default item limit. 默认条目上限。" {
		t.Errorf("DefaultLimit doc = %q", defaultLimit.Doc)
	}
	if defaultLimit.StartLine != 10 || defaultLimit.EndLine != 13 {
		t.Errorf("DefaultLimit lines = %d-%d, want 10-13", defaultLimit.StartLine, defaultLimit.EndLine)
	}
	maxRetries := findSymbol(syms, "service.go", "maxRetries", "")
	if maxRetries == nil || maxRetries.Kind != KindConst || maxRetries.Exported {
		t.Fatalf("maxRetries = %+v", maxRetries)
	}
	errNotFound := findSymbol(syms, "service.go", "ErrNotFound", "")
	if errNotFound == nil || errNotFound.Kind != KindVar || !errNotFound.Exported {
		t.Fatalf("ErrNotFound = %+v", errNotFound)
	}
	if errNotFound.Signature != `var ErrNotFound = "not found"` {
		t.Errorf("ErrNotFound signature = %q", errNotFound.Signature)
	}

	grouped := findSymbol(syms, "extras.go", "Grouped", "")
	if grouped == nil || grouped.Kind != KindStruct {
		t.Fatalf("Grouped = %+v", grouped)
	}
	if grouped.Doc != "Grouped is declared inside a type group." {
		t.Errorf("Grouped doc = %q", grouped.Doc)
	}
	if !strings.HasPrefix(grouped.Signature, "type Grouped struct {") {
		t.Errorf("Grouped signature = %q", grouped.Signature)
	}
	alias := findSymbol(syms, "extras.go", "Alias", "")
	if alias == nil || alias.Kind != KindType || alias.Signature != "type Alias = string" {
		t.Fatalf("Alias = %+v", alias)
	}

	for _, forbidden := range []string{"VendorOnly", "TestdataOnly", "NodeModulesOnly", "GeneratedOnly"} {
		for _, s := range syms {
			if s.Name == forbidden {
				t.Errorf("symbol %s should not be indexed", forbidden)
			}
		}
	}

	// Determinism: a second scan produces identical structures.
	idx2, err := IndexDir(fixtureDir)
	if err != nil {
		t.Fatalf("second IndexDir: %v", err)
	}
	if !reflect.DeepEqual(syms, idx2.Symbols()) {
		t.Error("IndexDir symbols not deterministic")
	}

	// Lookup matches plain names and receiver-qualified method selectors.
	if got := idx.Lookup("Store"); len(got) != 1 || got[0].Name != "Store" {
		t.Errorf("Lookup(Store) = %+v", got)
	}
	for _, q := range []string{"Set.Add", "(*Set).Add", "(*Set[T]).Add"} {
		got := idx.Lookup(q)
		if len(got) != 1 || got[0].Name != "Add" || got[0].Receiver != "Set" {
			t.Errorf("Lookup(%q) = %+v", q, got)
		}
	}
	if got := idx.Lookup("Summary"); len(got) != 2 {
		t.Errorf("Lookup(Summary) = %d matches, want 2", len(got))
	}
	if got := idx.Lookup("Missing"); len(got) != 0 {
		t.Errorf("Lookup(Missing) = %+v", got)
	}
}

func TestIndexDirSkipsVendorTestdataNodeModulesGitAndGenerated(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "repo")
	copyTree(t, fixtureDir, root)

	// Nested .git and vendor directories are built here because the repository
	// ignores vendor/ and refuses nested .git paths in tracked fixtures.
	vendorFile := filepath.Join(root, "vendor", "v", "v.go")
	if err := os.MkdirAll(filepath.Dir(vendorFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vendorFile, []byte("package v\n\nfunc VendorOnly() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(gitDir, "hooks.go")
	if err := os.WriteFile(gitFile, []byte("package git\n\nfunc GitOnly() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := IndexDir(root)
	if err != nil {
		t.Fatalf("IndexDir: %v", err)
	}
	for _, s := range idx.Symbols() {
		if strings.Contains(s.File, "vendor/") || strings.Contains(s.File, "testdata/") ||
			strings.Contains(s.File, "node_modules/") || strings.Contains(s.File, ".git/") ||
			s.File == "generated.go" {
			t.Errorf("indexed skipped file %q", s.File)
		}
		switch s.Name {
		case "VendorOnly", "TestdataOnly", "NodeModulesOnly", "GitOnly", "GeneratedOnly":
			t.Errorf("indexed skipped symbol %s", s.Name)
		}
	}
	if got := len(idx.Symbols()); got == 0 {
		t.Fatal("expected fixture symbols")
	}

	// IndexFiles also skips generated and non-Go files.
	idxFiles, err := IndexFiles([]string{
		fixturePath("service.go"),
		fixturePath("generated.go"),
		fixturePath("notes.md"),
		fixturePath("callers.go"),
	})
	if err != nil {
		t.Fatalf("IndexFiles: %v", err)
	}
	var files []string
	for _, s := range idxFiles.Symbols() {
		if len(files) == 0 || files[len(files)-1] != s.File {
			files = append(files, s.File)
		}
		if s.Name == "GeneratedOnly" {
			t.Error("IndexFiles indexed generated file")
		}
	}
	wantFiles := []string{displayPath(fixturePath("callers.go")), displayPath(fixturePath("service.go"))}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("IndexFiles files = %v, want %v", files, wantFiles)
	}
}

func TestIndexErrors(t *testing.T) {
	if _, err := IndexDir(fixturePath("service.go")); err == nil {
		t.Error("IndexDir on file should fail")
	}
	if _, err := IndexDir(filepath.Join("testdata", "does-not-exist")); err == nil {
		t.Error("IndexDir on missing dir should fail")
	}
	if _, err := IndexFiles([]string{fixturePath("missing.go")}); err == nil {
		t.Error("IndexFiles on missing file should fail")
	}
	bad := filepath.Join(t.TempDir(), "bad.go")
	if err := os.WriteFile(bad, []byte("package bad\nfunc Broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IndexFiles([]string{bad}); err == nil {
		t.Error("IndexFiles on malformed file should fail")
	}
	// IndexDir tolerates malformed files in a repository scan.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package bad\nfunc Broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	good := "package good\n\nfunc Good() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "good.go"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := IndexDir(dir)
	if err != nil {
		t.Fatalf("IndexDir with bad file: %v", err)
	}
	if len(idx.Symbols()) != 1 || idx.Symbols()[0].Name != "Good" {
		t.Errorf("IndexDir with bad file symbols = %+v", idx.Symbols())
	}
}

func TestFindCallers(t *testing.T) {
	idx, err := IndexDir(fixtureDir)
	if err != nil {
		t.Fatalf("IndexDir: %v", err)
	}

	newItemCallers := idx.FindCallers("NewItem")
	if len(newItemCallers) != 1 {
		t.Fatalf("FindCallers(NewItem) = %+v", newItemCallers)
	}
	c := newItemCallers[0]
	if c.File != "callers.go" || c.Line != 7 || c.Enclosing != "UseItem" {
		t.Errorf("NewItem caller = %+v", c)
	}
	if !c.Approximate || c.Note == "" {
		t.Errorf("caller should be marked approximate with a note: %+v", c)
	}
	if c.String() != "callers.go:7 UseItem" {
		t.Errorf("Caller.String() = %q", c.String())
	}

	normalizeCallers := idx.FindCallers("normalize")
	want := []struct {
		file string
		line int
		enc  string
	}{
		{"callers.go", 19, "Clean"},
		{"callers.go", 25, "IDs"},
		{"service.go", 58, "NewItem"},
	}
	if len(normalizeCallers) != len(want) {
		t.Fatalf("FindCallers(normalize) = %+v", normalizeCallers)
	}
	for i, w := range want {
		got := normalizeCallers[i]
		if got.File != w.file || got.Line != w.line || got.Enclosing != w.enc {
			t.Errorf("normalize caller[%d] = %+v, want %+v", i, got, w)
		}
		if !got.Approximate || got.Note == "" {
			t.Errorf("normalize caller[%d] not marked approximate: %+v", i, got)
		}
	}

	// Generic instantiation calls are unwrapped.
	mapCallers := idx.FindCallers("Map")
	if len(mapCallers) != 1 || mapCallers[0].File != "callers.go" || mapCallers[0].Line != 24 || mapCallers[0].Enclosing != "IDs" {
		t.Errorf("FindCallers(Map) = %+v", mapCallers)
	}

	// Method calls through a selector are matched by name.
	getCallers := idx.FindCallers("Get")
	if len(getCallers) != 1 || getCallers[0].File != "callers.go" || getCallers[0].Line != 14 || getCallers[0].Enclosing != "CallViaStore" {
		t.Errorf("FindCallers(Get) = %+v", getCallers)
	}
	// Qualified method queries reduce to the method name, still approximate.
	summaryCallers := idx.FindCallers("Item.Summary")
	if len(summaryCallers) != 1 || summaryCallers[0].Line != 8 || summaryCallers[0].Enclosing != "UseItem" {
		t.Errorf("FindCallers(Item.Summary) = %+v", summaryCallers)
	}
	if got := idx.FindCallers("NoSuchSymbol"); len(got) != 0 {
		t.Errorf("FindCallers(NoSuchSymbol) = %+v", got)
	}
	if got := idx.FindCallers(""); len(got) != 0 {
		t.Errorf("FindCallers(empty) = %+v", got)
	}

	// Package-level convenience helper matches the index method, deterministically.
	viaRoot, err := FindCallers(fixtureDir, "NewItem")
	if err != nil {
		t.Fatalf("FindCallers(root): %v", err)
	}
	if !reflect.DeepEqual(viaRoot, newItemCallers) {
		t.Errorf("FindCallers(root) = %+v, want %+v", viaRoot, newItemCallers)
	}
}

func TestOutline(t *testing.T) {
	outline, err := Outline(fixtureDir)
	if err != nil {
		t.Fatalf("Outline: %v", err)
	}
	idx, err := IndexDir(fixtureDir)
	if err != nil {
		t.Fatalf("IndexDir: %v", err)
	}
	if outline != idx.Outline() {
		t.Error("Outline(root) differs from Index.Outline()")
	}
	again, err := Outline(fixtureDir)
	if err != nil || again != outline {
		t.Errorf("Outline not deterministic: err=%v", err)
	}

	for _, want := range []string{
		".\n  callers.go\n",
		"    func UseItem(id string) Item // L6-10\n",
		"  service.go\n",
		"    type Store interface{} // L19-23\n",
		"    type Item struct{} // L32-39\n",
		"    type Set[T comparable] map[T]struct{} // L42\n",
		"    func Map[T any, U any](items []T, fn func(T) U) []U // L45-51\n",
		"    const DefaultLimit = 3 // L10-13\n",
		"  extras.go\n",
		"    type Grouped struct{} // L33-35\n",
		"    func (s *Set[T]) Add(v T) // L6-8\n",
	} {
		if !strings.Contains(outline, want) {
			t.Errorf("Outline missing %q:\n%s", want, outline)
		}
	}
	for _, forbidden := range []string{"BODY_SECRET", "GeneratedOnly", "VendorOnly", "Get(ctx", "Owner string", "Value string"} {
		if strings.Contains(outline, forbidden) {
			t.Errorf("Outline leaked %q:\n%s", forbidden, outline)
		}
	}
	// Top-level symbol lines only: one outline line per indexed symbol.
	symbolLines := 0
	for _, line := range strings.Split(outline, "\n") {
		if strings.HasPrefix(line, "    ") {
			symbolLines++
		}
	}
	if symbolLines != len(idx.Symbols()) {
		t.Errorf("outline symbol lines = %d, want %d", symbolLines, len(idx.Symbols()))
	}

	emptyDir := t.TempDir()
	if got, err := Outline(emptyDir); err != nil || got != "" {
		t.Errorf("Outline(empty) = %q, %v; want empty", got, err)
	}
	if _, err := Outline(fixturePath("missing")); err == nil {
		t.Error("Outline on missing root should fail")
	}
}

func TestIsGenerated(t *testing.T) {
	generated, err := os.ReadFile(fixturePath("generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsGenerated(generated) {
		t.Error("fixture generated.go not detected as generated")
	}
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"marker", "// Code generated by tool. DO NOT EDIT.\npackage p\n", true},
		{"marker after blank", "\n// Code generated by x; DO NOT EDIT.\n\npackage p\n", true},
		{"after package", "package p\n\n// Code generated by tool. DO NOT EDIT.\n", false},
		{"wrong marker", "// Code generated by tool.\npackage p\n", false},
		{"normal doc", "// Package p does things.\npackage p\n", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		if got := IsGenerated([]byte(tc.src)); got != tc.want {
			t.Errorf("IsGenerated(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEstimateTokens(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Errorf("EstimateTokens(empty) = %d, want 0", got)
	}
	if got := EstimateTokens("func f(x int) error"); got < 5 {
		t.Errorf("EstimateTokens(go signature) = %d, want >= 5", got)
	}
	long := EstimateTokens("a") + EstimateTokens(strings.Repeat("x", 40))
	if long < 4 {
		t.Errorf("long identifier estimate = %d, want >= 4", long)
	}
	unicodeText := EstimateTokens("// 世界")
	if unicodeText == 0 {
		t.Error("unicode estimate should be positive")
	}
	if a, b := EstimateTokens("func f() {}"), EstimateTokens("func f() {}"); a != b {
		t.Error("EstimateTokens not deterministic")
	}
}

func TestCallerAndErrorsSurface(t *testing.T) {
	if !errors.Is(ErrSymbolNotFound, ErrSymbolNotFound) || !errors.Is(ErrUnsupported, ErrUnsupported) {
		t.Fatal("sentinels must match themselves")
	}
}
