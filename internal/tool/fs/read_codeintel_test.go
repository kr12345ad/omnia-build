package fs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCodeIntelFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "service.go")
	var b strings.Builder
	b.WriteString("package demo\n\nimport \"fmt\"\n\n")
	b.WriteString("// Config is a test config.\ntype Config struct {\n\tName string\n}\n\n")
	b.WriteString("// Target does the work.\nfunc Target(cfg Config) string {\n\tBODY_MARKER := cfg.Name\n")
	for i := 0; i < 90; i++ {
		b.WriteString("\tfmt.Println(BODY_MARKER)\n")
	}
	b.WriteString("\treturn BODY_MARKER\n}\n\n")
	b.WriteString("func Helper() string { return \"helper\" }\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func TestReadCodeIntelSkeletonAndSymbol(t *testing.T) {
	_, path := writeCodeIntelFixture(t)
	tool := &ReadTool{}

	skeleton := tool.Execute(context.Background(), map[string]any{
		"file_path": path,
		"mode":      "skeleton",
	}, "")
	if !skeleton.Success {
		t.Fatalf("skeleton read failed: %s", skeleton.Error)
	}
	out := skeleton.FormatForLLM()
	if !strings.Contains(out, "func Target(") || !strings.Contains(out, "type Config struct") {
		t.Fatalf("skeleton missing declarations:\n%s", out)
	}
	if strings.Contains(out, "BODY_MARKER") {
		t.Fatalf("skeleton included a function body:\n%s", out)
	}

	symbol := tool.Execute(context.Background(), map[string]any{
		"file_path": path,
		"mode":      "symbol",
		"symbol":    "Target",
	}, "")
	if !symbol.Success {
		t.Fatalf("symbol read failed: %s", symbol.Error)
	}
	symbolOut := symbol.FormatForLLM()
	if !strings.Contains(symbolOut, "BODY_MARKER") || !strings.Contains(symbolOut, "func Target") {
		t.Fatalf("symbol slice missing target body:\n%s", symbolOut)
	}
}

func TestReadCodeIntelRangeAndDefault(t *testing.T) {
	_, path := writeCodeIntelFixture(t)
	tool := &ReadTool{}

	ranged := tool.Execute(context.Background(), map[string]any{
		"file_path":  path,
		"mode":       "range",
		"start_line": 6,
		"end_line":   9,
	}, "")
	if !ranged.Success {
		t.Fatalf("range read failed: %s", ranged.Error)
	}
	out := ranged.FormatForLLM()
	if !strings.Contains(out, "type Config struct") || strings.Contains(out, "BODY_MARKER") {
		t.Fatalf("range read wrong content:\n%s", out)
	}

	full := tool.Execute(context.Background(), map[string]any{"file_path": path}, "")
	if !full.Success || len(full.Lines) == 0 {
		t.Fatalf("default read did not return numbered lines: %+v", full)
	}
	if !strings.Contains(full.FormatForLLM(), "BODY_MARKER") {
		t.Fatalf("default read missing body:\n%s", full.FormatForLLM())
	}
}

func TestReadCodeIntelAnchorsForceFullAndNonGoFallsBack(t *testing.T) {
	_, path := writeCodeIntelFixture(t)
	tool := &ReadTool{}

	anchored := tool.Execute(context.Background(), map[string]any{
		"file_path": path,
		"mode":      "skeleton",
		"anchors":   true,
	}, "")
	if !anchored.Success || len(anchored.Lines) == 0 {
		t.Fatalf("anchors did not force full read: %+v", anchored)
	}
	if !strings.Contains(anchored.FormatForLLM(), "BODY_MARKER") {
		t.Fatalf("anchored full read missing body:\n%s", anchored.FormatForLLM())
	}

	nonGo := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(nonGo, []byte("plain text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := tool.Execute(context.Background(), map[string]any{
		"file_path": nonGo,
		"mode":      "auto",
	}, "")
	if !fallback.Success || !strings.Contains(fallback.FormatForLLM(), "plain text") {
		t.Fatalf("non-Go auto read did not fall back: %+v", fallback)
	}
	explicit := tool.Execute(context.Background(), map[string]any{
		"file_path": nonGo,
		"mode":      "skeleton",
	}, "")
	if explicit.Success || !strings.Contains(explicit.Error, "not a Go source file") {
		t.Fatalf("non-Go explicit skeleton should fail clearly: %+v", explicit)
	}
}

func TestReadCodeIntelMissingSymbol(t *testing.T) {
	_, path := writeCodeIntelFixture(t)
	result := (&ReadTool{}).Execute(context.Background(), map[string]any{
		"file_path": path,
		"mode":      "symbol",
		"symbol":    "Missing",
	}, "")
	if result.Success || !strings.Contains(result.Error, "symbol not found") {
		t.Fatalf("missing symbol result = %+v", result)
	}
}
