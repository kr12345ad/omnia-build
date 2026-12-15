package codeintel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func writeTempGo(t *testing.T, dir, name, src string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSelectAutoResolution(t *testing.T) {
	dir := t.TempDir()
	small := writeTempGo(t, dir, "small.go", "package p\n\nfunc F() {}\n")
	sel, err := Select(small, ModeAuto, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(auto small): %v", err)
	}
	if sel.Mode != ModeFull {
		t.Errorf("auto small mode = %v, want full", sel.Mode)
	}
	if sel.Text != "package p\n\nfunc F() {}" {
		t.Errorf("auto small text = %q", sel.Text)
	}
	if sel.StartLine != 1 || sel.EndLine != 3 {
		t.Errorf("auto small lines = %d-%d, want 1-3", sel.StartLine, sel.EndLine)
	}
	if sel.Tokens != EstimateTokens(sel.Text) || sel.Tokens == 0 {
		t.Errorf("auto small tokens = %d, want %d", sel.Tokens, EstimateTokens(sel.Text))
	}
	if sel.Truncated || sel.Unsupported || sel.Note != "" {
		t.Errorf("auto small flags = %+v", sel)
	}

	// Empty mode string means auto.
	selEmpty, err := Select(small, "", "", 0, 0)
	if err != nil || selEmpty.Mode != ModeFull || selEmpty.Text != sel.Text {
		t.Errorf("empty mode = %+v, err=%v", selEmpty, err)
	}

	// Large files auto-resolve to skeleton.
	var large strings.Builder
	large.WriteString("package p\n\n")
	for i := range 85 {
		fmt.Fprintf(&large, "// filler line %d\n", i)
	}
	large.WriteString("// Alpha does work.\nfunc Alpha(x int) int {\n\treturn x + 1\n}\n\n")
	large.WriteString("func Beta() {}\n")
	largeFile := writeTempGo(t, dir, "large.go", large.String())
	selLarge, err := Select(largeFile, ModeAuto, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(auto large): %v", err)
	}
	if selLarge.Mode != ModeSkeleton {
		t.Errorf("auto large mode = %v, want skeleton", selLarge.Mode)
	}
	if !strings.Contains(selLarge.Text, "func Alpha(x int) int // L") || !strings.Contains(selLarge.Text, "func Beta() // L") {
		t.Errorf("auto large skeleton missing signatures:\n%s", selLarge.Text)
	}
	if strings.Contains(selLarge.Text, "return x + 1") || strings.Contains(selLarge.Text, "filler line") {
		t.Errorf("auto large skeleton leaked body/comment:\n%s", selLarge.Text)
	}

	// Symbol argument takes precedence in auto mode.
	selSym, err := Select(fixturePath("service.go"), ModeAuto, "NewItem", 0, 0)
	if err != nil {
		t.Fatalf("Select(auto symbol): %v", err)
	}
	wantSlice, err := Slice(fixturePath("service.go"), "NewItem")
	if err != nil {
		t.Fatal(err)
	}
	if selSym.Mode != ModeSymbol || selSym.Text != wantSlice {
		t.Errorf("auto symbol mode=%v text matches slice=%v", selSym.Mode, selSym.Text == wantSlice)
	}
	if selSym.StartLine != 54 || selSym.EndLine != 62 {
		t.Errorf("auto symbol lines = %d-%d, want 54-62", selSym.StartLine, selSym.EndLine)
	}
	if selSym.Tokens != EstimateTokens(selSym.Text) || selSym.Tokens == 0 || selSym.Truncated {
		t.Errorf("auto symbol tokens/truncated = %d/%v", selSym.Tokens, selSym.Truncated)
	}

	// Line arguments take precedence over size-based skeleton selection.
	selRange, err := Select(fixturePath("service.go"), ModeAuto, "", 54, 56)
	if err != nil {
		t.Fatalf("Select(auto range): %v", err)
	}
	if selRange.Mode != ModeRange {
		t.Errorf("auto range mode = %v, want range", selRange.Mode)
	}
	if selRange.Text != "func NewItem(id, name string) Item {\n\tlimit := DefaultLimit\n\treturn Item{" {
		t.Errorf("auto range text = %q", selRange.Text)
	}
	if selRange.StartLine != 54 || selRange.EndLine != 56 {
		t.Errorf("auto range lines = %d-%d, want 54-56", selRange.StartLine, selRange.EndLine)
	}
}

func TestSelectExplicitModes(t *testing.T) {
	source, err := os.ReadFile(fixturePath("service.go"))
	if err != nil {
		t.Fatal(err)
	}
	fullText := strings.TrimSuffix(string(source), "\n")
	lineCount := len(strings.Split(fullText, "\n"))

	skel, err := Select(fixturePath("service.go"), ModeSkeleton, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(skeleton): %v", err)
	}
	wantSkel, err := Skeleton(fixturePath("service.go"))
	if err != nil {
		t.Fatal(err)
	}
	if skel.Mode != ModeSkeleton || skel.Text != wantSkel {
		t.Errorf("skeleton selection differs from Skeleton()")
	}
	if skel.StartLine != 1 || skel.EndLine != lineCount {
		t.Errorf("skeleton anchors = %d-%d, want 1-%d", skel.StartLine, skel.EndLine, lineCount)
	}
	if skel.Tokens != EstimateTokens(skel.Text) || skel.Tokens == 0 || skel.Tokens > 200 {
		t.Errorf("skeleton tokens = %d", skel.Tokens)
	}
	if strings.Contains(skel.Text, "BODY_SECRET") {
		t.Errorf("skeleton leaked body:\n%s", skel.Text)
	}

	full, err := Select(fixturePath("service.go"), ModeFull, "ignored", 50, 60)
	if err != nil {
		t.Fatalf("Select(full): %v", err)
	}
	if full.Mode != ModeFull || full.Text != fullText {
		t.Errorf("full text mismatch (mode=%v len=%d want=%d)", full.Mode, len(full.Text), len(fullText))
	}
	if full.StartLine != 1 || full.EndLine != lineCount {
		t.Errorf("full anchors = %d-%d, want 1-%d", full.StartLine, full.EndLine, lineCount)
	}
	if full.Tokens != EstimateTokens(full.Text) || full.Truncated {
		t.Errorf("full tokens/truncated = %d/%v", full.Tokens, full.Truncated)
	}
	if !strings.Contains(full.Text, "BODY_SECRET_newitem") {
		t.Error("full mode should include file bodies")
	}

	// Range mode without bounds returns the whole file.
	whole, err := Select(fixturePath("service.go"), ModeRange, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(range all): %v", err)
	}
	if whole.Text != fullText || whole.StartLine != 1 || whole.EndLine != lineCount {
		t.Errorf("range all mismatch: anchors %d-%d", whole.StartLine, whole.EndLine)
	}

	rng, err := Select(fixturePath("service.go"), ModeRange, "", 10, 12)
	if err != nil {
		t.Fatalf("Select(range 10-12): %v", err)
	}
	wantRange := "const (\n\tDefaultLimit = 3\n\tmaxRetries   = 2"
	if rng.Text != wantRange {
		t.Errorf("range 10-12 text = %q, want %q", rng.Text, wantRange)
	}
	if rng.StartLine != 10 || rng.EndLine != 12 {
		t.Errorf("range 10-12 anchors = %d-%d", rng.StartLine, rng.EndLine)
	}

	// End beyond EOF clamps; start beyond EOF yields an empty, explained result.
	clamped, err := Select(fixturePath("service.go"), ModeRange, "", 70, 999)
	if err != nil {
		t.Fatalf("Select(range clamp): %v", err)
	}
	if clamped.StartLine != 70 || clamped.EndLine != lineCount {
		t.Errorf("clamped anchors = %d-%d, want 70-%d", clamped.StartLine, clamped.EndLine, lineCount)
	}
	beyond, err := Select(fixturePath("service.go"), ModeRange, "", 100, 0)
	if err != nil {
		t.Fatalf("Select(range beyond): %v", err)
	}
	if beyond.Text != "" || beyond.Tokens != 0 || beyond.StartLine != 0 || beyond.EndLine != 0 ||
		!strings.Contains(beyond.Note, "beyond end of file") {
		t.Errorf("beyond range = %+v", beyond)
	}
	if _, err := Select(fixturePath("service.go"), ModeRange, "", 10, 5); err == nil ||
		!strings.Contains(err.Error(), "invalid line range") {
		t.Errorf("reversed range error = %v", err)
	}
	if _, err := Select(fixturePath("service.go"), ModeRange, "", 0, -1); err == nil {
		t.Error("negative end range should fail")
	}

	// Offset-only range extends to the end of the file.
	openEnd, err := Select(smallFileForRange(t), ModeRange, "", 2, 0)
	if err != nil {
		t.Fatalf("Select(open end): %v", err)
	}
	if openEnd.Text != "// b\n// c" || openEnd.StartLine != 2 || openEnd.EndLine != 3 {
		t.Errorf("open range = %+v", openEnd)
	}
}

func smallFileForRange(t *testing.T) string {
	t.Helper()
	return writeTempGo(t, t.TempDir(), "r.go", "package p\n// b\n// c\n")
}

func TestSelectEmptyFileAndErrors(t *testing.T) {
	dir := t.TempDir()
	empty := writeTempGo(t, dir, "empty.go", "")
	if _, err := Select(empty, ModeAuto, "", 0, 0); err == nil {
		t.Error("zero-byte Go file has no package clause and should fail to parse")
	}
	packageOnly := writeTempGo(t, dir, "package_only.go", "package p\n")
	pkgSel, err := Select(packageOnly, ModeAuto, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(package only): %v", err)
	}
	if pkgSel.Mode != ModeFull || pkgSel.Text != "package p" || pkgSel.StartLine != 1 || pkgSel.EndLine != 1 {
		t.Errorf("package-only selection = %+v", pkgSel)
	}

	if _, err := Select(fixturePath("service.go"), ReadMode("bogus"), "", 0, 0); err == nil ||
		!strings.Contains(err.Error(), "invalid read mode") {
		t.Errorf("invalid mode error = %v", err)
	}
	if _, err := Select(fixturePath("service.go"), ModeSymbol, "", 0, 0); err == nil {
		t.Error("symbol mode without symbol should fail")
	}
	if _, err := Select(fixturePath("service.go"), ModeSymbol, "Missing", 0, 0); !errors.Is(err, ErrSymbolNotFound) {
		t.Errorf("missing symbol error = %v, want ErrSymbolNotFound", err)
	}
	if _, err := Select(fixturePath("missing.go"), ModeAuto, "", 0, 0); err == nil {
		t.Error("missing Go file should fail")
	}
	bad := writeTempGo(t, dir, "bad.go", "package bad\nfunc Broken( {\n")
	if _, err := Select(bad, ModeAuto, "", 0, 0); err == nil {
		t.Error("malformed Go file should fail")
	}
}

func TestSelectUnsupportedNonGo(t *testing.T) {
	modes := []ReadMode{ModeAuto, ModeSkeleton, ModeSymbol, ModeRange, ModeFull}
	for _, mode := range modes {
		sel, err := Select(fixturePath("notes.md"), mode, "Item", 1, 2)
		if err != nil {
			t.Fatalf("Select(notes.md, %s) returned error: %v", mode, err)
		}
		if !sel.Unsupported {
			t.Errorf("Select(notes.md, %s) Unsupported = false", mode)
		}
		if sel.Mode != mode {
			t.Errorf("Select(notes.md, %s) Mode = %q", mode, sel.Mode)
		}
		if !strings.Contains(sel.Text, "unsupported") || !strings.Contains(sel.Text, "notes.md") {
			t.Errorf("Select(notes.md, %s) Text = %q", mode, sel.Text)
		}
		if strings.Contains(sel.Text, "package ") || strings.Contains(sel.Text, "type ") {
			t.Errorf("Select(notes.md, %s) produced fake skeleton: %q", mode, sel.Text)
		}
		if sel.Note == "" || !strings.Contains(sel.Note, "unsupported") {
			t.Errorf("Select(notes.md, %s) Note = %q", mode, sel.Note)
		}
		if sel.Tokens != EstimateTokens(sel.Text) || sel.Tokens == 0 {
			t.Errorf("Select(notes.md, %s) Tokens = %d, want %d", mode, sel.Tokens, EstimateTokens(sel.Text))
		}
		if sel.Path != fixturePath("notes.md") {
			t.Errorf("Select(notes.md, %s) Path = %q", mode, sel.Path)
		}
	}

	// Non-Go paths are rejected as unsupported before any file read.
	sel, err := Select(filepath.Join(t.TempDir(), "missing.json"), ModeSkeleton, "", 0, 0)
	if err != nil || !sel.Unsupported {
		t.Errorf("missing non-Go Select = %+v, err=%v", sel, err)
	}
	if _, err := Select(fixturePath("notes.md"), ReadMode("nope"), "", 0, 0); err == nil {
		t.Error("invalid mode should fail even for non-Go paths")
	}
}

func TestSelectBoundsAndRuneSafety(t *testing.T) {
	dir := t.TempDir()

	// Full/range text is bounded to MaxSelectTokens and reports truncation.
	var long strings.Builder
	long.WriteString("package p\n\n")
	for i := range 400 {
		fmt.Fprintf(&long, "var V%d = %d\n", i, i)
	}
	longFile := writeTempGo(t, dir, "long.go", long.String())

	full, err := Select(longFile, ModeFull, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(long full): %v", err)
	}
	if !full.Truncated || full.Tokens > MaxSelectTokens || full.Tokens != EstimateTokens(full.Text) {
		t.Errorf("long full truncated=%v tokens=%d", full.Truncated, full.Tokens)
	}
	if !strings.Contains(full.Text, "[truncated at 1500-token budget]") {
		t.Error("long full missing truncation marker")
	}
	if full.Note != "truncated to fit 1500-token budget" {
		t.Errorf("long full note = %q", full.Note)
	}
	if full.EndLine == 0 || full.EndLine >= 400 {
		t.Errorf("long full EndLine = %d, want a bounded line", full.EndLine)
	}
	if strings.Contains(full.Text, "var V399") {
		t.Error("long full was not bounded")
	}

	rng, err := Select(longFile, ModeRange, "", 1, 400)
	if err != nil {
		t.Fatalf("Select(long range): %v", err)
	}
	if !rng.Truncated || rng.Tokens > MaxSelectTokens || rng.Note == "" {
		t.Errorf("long range = truncated %v tokens %d note %q", rng.Truncated, rng.Tokens, rng.Note)
	}

	// Skeleton is bounded too.
	var many strings.Builder
	many.WriteString("package p\n\n")
	for i := range 250 {
		fmt.Fprintf(&many, "func F%d() {}\n", i)
	}
	manyFile := writeTempGo(t, dir, "many.go", many.String())
	skel, err := Select(manyFile, ModeSkeleton, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(many skeleton): %v", err)
	}
	if !skel.Truncated || skel.Tokens > MaxSelectTokens {
		t.Errorf("many skeleton truncated=%v tokens=%d", skel.Truncated, skel.Tokens)
	}
	if !strings.Contains(skel.Text, "[truncated at 1500-token budget]") {
		t.Error("many skeleton missing truncation marker")
	}
	if skel.StartLine != 1 || skel.EndLine <= 80 {
		t.Errorf("many skeleton anchors = %d-%d", skel.StartLine, skel.EndLine)
	}
	autoMany, err := Select(manyFile, ModeAuto, "", 0, 0)
	if err != nil {
		t.Fatalf("Select(many auto): %v", err)
	}
	if autoMany.Mode != ModeSkeleton || !autoMany.Truncated {
		t.Errorf("many auto mode=%v truncated=%v", autoMany.Mode, autoMany.Truncated)
	}

	// A huge single first line is cut on rune boundaries, never bytes.
	wide := "package p\nvar S = \"" + strings.Repeat("世界", 8000) + "\"\n"
	wideFile := writeTempGo(t, dir, "wide.go", wide)
	wideSel, err := Select(wideFile, ModeRange, "", 2, 2)
	if err != nil {
		t.Fatalf("Select(wide range): %v", err)
	}
	if !wideSel.Truncated || wideSel.Tokens > MaxSelectTokens {
		t.Errorf("wide range truncated=%v tokens=%d", wideSel.Truncated, wideSel.Tokens)
	}
	if !utf8.ValidString(wideSel.Text) || strings.ContainsRune(wideSel.Text, utf8.RuneError) {
		t.Error("wide range truncated inside a UTF-8 rune")
	}
	if wideSel.StartLine != 2 || wideSel.EndLine != 2 {
		t.Errorf("wide range anchors = %d-%d, want 2-2", wideSel.StartLine, wideSel.EndLine)
	}
	if !strings.HasPrefix(wideSel.Text, "var S = \"世界") {
		t.Errorf("wide range prefix = %q", wideSel.Text[:min(len(wideSel.Text), 40)])
	}

	// Determinism.
	again, err := Select(longFile, ModeFull, "", 0, 0)
	if err != nil || again != full {
		t.Errorf("Select not deterministic: err=%v", err)
	}
}
