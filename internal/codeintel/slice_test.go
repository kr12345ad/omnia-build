package codeintel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSliceNewItemIncludesDirectReferencesOnly(t *testing.T) {
	out, err := Slice(fixturePath("service.go"), "NewItem")
	if err != nil {
		t.Fatalf("Slice(NewItem): %v", err)
	}
	for _, want := range []string{
		"// testdata/fixture/service.go:54-62 func NewItem\n",
		"// NewItem builds an item, referencing DefaultLimit, normalize, shortID, Item, and Details.",
		"func NewItem(id, name string) Item {",
		"BODY_SECRET_newitem",
		"// testdata/fixture/service.go:10-13 const DefaultLimit (referenced)\n",
		"DefaultLimit = 3",
		"// testdata/fixture/service.go:26-29 struct Details (referenced)\n",
		"type Details struct {",
		"// testdata/fixture/service.go:32-39 struct Item (referenced)\n",
		"type Item struct {",
		"Meta    struct {",
		"// testdata/fixture/service.go:64-66 func normalize (referenced)\n",
		"func normalize(s string) string {",
		"BODY_SECRET_normalize",
		"// testdata/fixture/service.go:68-73 func shortID (referenced)\n",
		"func shortID(id string) string {",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Slice(NewItem) missing %q:\n%s", want, out)
		}
	}
	// Exactly the target plus its five directly referenced declarations.
	if got := strings.Count(out, "(referenced)"); got != 5 {
		t.Errorf("referenced section count = %d, want 5:\n%s", got, out)
	}
	for _, forbidden := range []string{
		"BODY_SECRET_map", "BODY_SECRET_add", "BODY_SECRET_summary",
		"BODY_SECRET_details", "BODY_SECRET_label", "BODY_SECRET_extra",
		"type Store interface", "func (s *Set[T]) Add", "func Map[", "func WithExtra",
		"BODY_SECRET_newitem_other",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("Slice(NewItem) leaked %q:\n%s", forbidden, out)
		}
	}
	if strings.Contains(out, "// testdata/fixture/service.go:1-") {
		t.Errorf("Slice(NewItem) included the whole file:\n%s", out)
	}

	again, err := Slice(fixturePath("service.go"), "NewItem")
	if err != nil || again != out {
		t.Errorf("Slice not deterministic: err=%v", err)
	}
}

func TestSliceStructAndMethodSelectors(t *testing.T) {
	itemOut, err := Slice(fixturePath("service.go"), "Item")
	if err != nil {
		t.Fatalf("Slice(Item): %v", err)
	}
	if !strings.Contains(itemOut, "// testdata/fixture/service.go:32-39 struct Item\n") ||
		!strings.Contains(itemOut, "// testdata/fixture/service.go:26-29 struct Details (referenced)\n") {
		t.Errorf("Slice(Item) headers wrong:\n%s", itemOut)
	}
	if strings.Contains(itemOut, "DefaultLimit") || strings.Contains(itemOut, "BODY_SECRET_newitem") {
		t.Errorf("Slice(Item) pulled unrelated symbols:\n%s", itemOut)
	}

	// Methods resolve by Receiver.Method, pointer form, or bare name when unique.
	for _, q := range []string{"Item.Summary", "(*Item).Summary"} {
		out, err := Slice(fixturePath("extras.go"), q)
		if err != nil {
			t.Fatalf("Slice(%s): %v", q, err)
		}
		for _, want := range []string{
			"// testdata/fixture/extras.go:11-13 method Item.Summary\n",
			"BODY_SECRET_summary",
			"// testdata/fixture/service.go:32-39 struct Item (referenced)\n",
			"// testdata/fixture/service.go:68-73 func shortID (referenced)\n",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("Slice(%s) missing %q:\n%s", q, want, out)
			}
		}
		// Direct references only: Details is referenced by Item, not by Summary.
		if strings.Contains(out, "type Details struct") || strings.Contains(out, "BODY_SECRET_details") {
			t.Errorf("Slice(%s) included transitive/unrelated declarations:\n%s", q, out)
		}
	}

	// Generic receiver method with bracketed receiver selector.
	addOut, err := Slice(fixturePath("extras.go"), "(*Set[T]).Add")
	if err != nil {
		t.Fatalf("Slice((*Set[T]).Add): %v", err)
	}
	for _, want := range []string{
		"// testdata/fixture/extras.go:6-8 method Set.Add\n",
		"BODY_SECRET_add",
		"// testdata/fixture/service.go:42 type Set (referenced)\n",
		"type Set[T comparable] map[T]struct{}",
	} {
		if !strings.Contains(addOut, want) {
			t.Errorf("Slice(Add) missing %q:\n%s", want, addOut)
		}
	}
	if strings.Contains(addOut, "BODY_SECRET_summary") {
		t.Errorf("Slice(Add) leaked sibling method:\n%s", addOut)
	}
}

func TestSliceCrossFileGroupedAndValueDeclarations(t *testing.T) {
	// Declarations in sibling files of the same package participate.
	extraOut, err := Slice(fixturePath("extras.go"), "WithExtra")
	if err != nil {
		t.Fatalf("Slice(WithExtra): %v", err)
	}
	for _, want := range []string{
		"// testdata/fixture/extras.go:26-28 func WithExtra\n",
		"BODY_SECRET_extra",
		"// testdata/fixture/extra.go:4-6 struct Extra (referenced)\n",
		"type Extra struct {",
		"// testdata/fixture/extra.go:8-10 func extraHelper (referenced)\n",
		"BODY_SECRET_extrahelper",
	} {
		if !strings.Contains(extraOut, want) {
			t.Errorf("Slice(WithExtra) missing %q:\n%s", want, extraOut)
		}
	}
	// Transitive declarations stay out: extraHelper's body references
	// maxRetries, but its const declaration must not be pulled in.
	if got := strings.Count(extraOut, "(referenced)"); got != 2 {
		t.Errorf("Slice(WithExtra) referenced sections = %d, want 2:\n%s", got, extraOut)
	}
	if strings.Contains(extraOut, "const (") || strings.Contains(extraOut, "DefaultLimit") || strings.Contains(extraOut, "maxRetries   = 2") {
		t.Errorf("Slice(WithExtra) included transitive dependencies:\n%s", extraOut)
	}

	// Types inside a grouped type block are rendered as standalone declarations.
	groupedOut, err := Slice(fixturePath("extras.go"), "Grouped")
	if err != nil {
		t.Fatalf("Slice(Grouped): %v", err)
	}
	for _, want := range []string{
		"// testdata/fixture/extras.go:33-35 struct Grouped\n",
		"// Grouped is declared inside a type group.",
		"type Grouped struct {",
		"Value string",
	} {
		if !strings.Contains(groupedOut, want) {
			t.Errorf("Slice(Grouped) missing %q:\n%s", want, groupedOut)
		}
	}
	if strings.Contains(groupedOut, "type (") || strings.Contains(groupedOut, "Alias") {
		t.Errorf("Slice(Grouped) kept group wrapper or sibling:\n%s", groupedOut)
	}

	aliasOut, err := Slice(fixturePath("extras.go"), "Alias")
	if err != nil {
		t.Fatalf("Slice(Alias): %v", err)
	}
	if !strings.Contains(aliasOut, "type Alias = string") || !strings.Contains(aliasOut, "grouped types inside a type block.") {
		t.Errorf("Slice(Alias) = %s", aliasOut)
	}

	// Grouped const extraction keeps the group intact (iota-safe) and its doc.
	constOut, err := Slice(fixturePath("service.go"), "DefaultLimit")
	if err != nil {
		t.Fatalf("Slice(DefaultLimit): %v", err)
	}
	for _, want := range []string{
		"// testdata/fixture/service.go:10-13 const DefaultLimit\n",
		"DefaultLimit is the default item limit. 默认条目上限。",
		"const (",
		"DefaultLimit = 3",
		"maxRetries   = 2",
	} {
		if !strings.Contains(constOut, want) {
			t.Errorf("Slice(DefaultLimit) missing %q:\n%s", want, constOut)
		}
	}
}

func TestSliceErrorsAndMissingSymbols(t *testing.T) {
	_, err := Slice(fixturePath("service.go"), "NoSuchSymbol")
	if !errors.Is(err, ErrSymbolNotFound) {
		t.Errorf("missing symbol error = %v, want ErrSymbolNotFound", err)
	}
	if err == nil || !strings.Contains(err.Error(), "NoSuchSymbol") {
		t.Errorf("missing symbol error detail = %v", err)
	}
	if _, err := Slice(fixturePath("service.go"), "  "); !errors.Is(err, ErrSymbolNotFound) {
		t.Errorf("empty symbol error = %v, want ErrSymbolNotFound", err)
	}

	_, err = Slice(fixturePath("extras.go"), "Summary")
	if err == nil || !strings.Contains(err.Error(), "ambiguous") ||
		!strings.Contains(err.Error(), "(Item).Summary") || !strings.Contains(err.Error(), "(Details).Summary") {
		t.Errorf("ambiguous symbol error = %v", err)
	}
	if errors.Is(err, ErrSymbolNotFound) {
		t.Errorf("ambiguous symbol should not be ErrSymbolNotFound: %v", err)
	}

	if _, err := Slice(fixturePath("notes.md"), "Anything"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("non-Go Slice error = %v, want ErrUnsupported", err)
	}
	if _, err := Slice(fixturePath("missing.go"), "Anything"); err == nil {
		t.Error("Slice on missing file should fail")
	}

	bad := filepath.Join(t.TempDir(), "bad.go")
	if err := os.WriteFile(bad, []byte("package bad\nfunc Broken( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Slice(bad, "Broken"); err == nil {
		t.Error("Slice on malformed file should fail")
	}
}

func TestSliceBoundsDependenciesAndTokens(t *testing.T) {
	dir := t.TempDir()
	var src strings.Builder
	src.WriteString("package bound\n\n")
	for i := range 10 {
		fmt.Fprintf(&src, "const C%d = %d\n", i, i)
	}
	src.WriteString("\n")
	for i := range 10 {
		fmt.Fprintf(&src, "type T%d struct{ X int }\n", i)
	}
	src.WriteString("\nfunc Target() int {\n")
	for i := range 10 {
		fmt.Fprintf(&src, "\t_ = T%d{}\n", i)
	}
	src.WriteString("\treturn C0 + C1 + C2 + C3 + C4 + C5 + C6 + C7 + C8 + C9\n}\n")
	boundFile := filepath.Join(dir, "bound.go")
	if err := os.WriteFile(boundFile, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Slice(boundFile, "Target")
	if err != nil {
		t.Fatalf("Slice(Target): %v", err)
	}
	if got := strings.Count(out, "(referenced)"); got != MaxSliceDeps {
		t.Errorf("bounded slice referenced sections = %d, want %d:\n%s", got, MaxSliceDeps, out)
	}
	if !strings.Contains(out, "// … 12 more referenced declarations omitted (limit 8)") {
		t.Errorf("bounded slice missing omission marker:\n%s", out)
	}
	if strings.Contains(out, "const C8 = 8") || strings.Contains(out, "type T0 struct") {
		t.Errorf("bounded slice kept declarations past the limit:\n%s", out)
	}
	if EstimateTokens(out) > MaxSelectTokens {
		t.Errorf("bounded slice tokens = %d, want <= %d", EstimateTokens(out), MaxSelectTokens)
	}

	sel, err := Select(boundFile, ModeSymbol, "Target", 0, 0)
	if err != nil {
		t.Fatalf("Select(Target): %v", err)
	}
	if !sel.Truncated {
		t.Error("Select(Target) should mark dependency truncation")
	}
	if !strings.Contains(sel.Note, "12 referenced declarations omitted (limit 8)") {
		t.Errorf("Select(Target) note = %q", sel.Note)
	}
	if sel.StartLine == 0 || sel.EndLine < sel.StartLine {
		t.Errorf("Select(Target) line anchors = %d-%d", sel.StartLine, sel.EndLine)
	}

	// One huge function body is bounded by MaxSelectTokens.
	var big strings.Builder
	big.WriteString("package big\n\nfunc Huge() int {\n\tx := 0\n")
	for range 400 {
		big.WriteString("\tx = x + 1\n")
	}
	big.WriteString("\treturn x\n}\n")
	bigFile := filepath.Join(dir, "big.go")
	if err := os.WriteFile(bigFile, []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	hugeOut, err := Slice(bigFile, "Huge")
	if err != nil {
		t.Fatalf("Slice(Huge): %v", err)
	}
	if EstimateTokens(hugeOut) > MaxSelectTokens {
		t.Errorf("huge slice tokens = %d, want <= %d", EstimateTokens(hugeOut), MaxSelectTokens)
	}
	if !strings.Contains(hugeOut, "[truncated at 1500-token budget]") {
		t.Errorf("huge slice missing truncation marker:\n%s", hugeOut[max(0, len(hugeOut)-120):])
	}
	if !strings.Contains(hugeOut, "func Huge() int {") {
		t.Error("huge slice lost its leading lines")
	}

	selBig, err := Select(bigFile, ModeSymbol, "Huge", 0, 0)
	if err != nil {
		t.Fatalf("Select(Huge): %v", err)
	}
	if !selBig.Truncated || !strings.Contains(selBig.Note, "truncated to fit 1500-token budget") {
		t.Errorf("Select(Huge) truncated=%v note=%q", selBig.Truncated, selBig.Note)
	}
	if selBig.Tokens != EstimateTokens(selBig.Text) || selBig.Tokens > MaxSelectTokens {
		t.Errorf("Select(Huge) tokens = %d, estimate = %d", selBig.Tokens, EstimateTokens(selBig.Text))
	}
}
