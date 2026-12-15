package lsp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveGoplsDiagnosticsSymbolsHover(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/lsptest\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(dir, "main.go")
	src := `package main

func greet(name string) string {
	return "hi " + name
}

func main() {
	_ = greet("world")
	_ = missingSymbol
}
`
	if err := os.WriteFile(mainPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager()
	defer func() { _ = m.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	diags, err := m.Diagnostics(ctx, mainPath)
	if err != nil {
		t.Fatalf("Diagnostics: %v", err)
	}
	if len(diags) == 0 {
		t.Fatal("expected diagnostics for undefined symbol")
	}
	found := false
	for _, d := range diags {
		if strings.Contains(d.Message, "missingSymbol") || strings.Contains(d.Message, "undefined") {
			found = true
			if d.Line <= 0 || d.Column <= 0 {
				t.Fatalf("diagnostic lacks 1-based position: %+v", d)
			}
		}
	}
	if !found {
		t.Fatalf("expected undefined-symbol diagnostic, got %+v", diags)
	}

	syms, err := m.DocumentSymbols(ctx, mainPath)
	if err != nil {
		t.Fatalf("DocumentSymbols: %v", err)
	}
	if !symbolsContain(syms, "greet") || !symbolsContain(syms, "main") {
		t.Fatalf("symbols = %+v, want greet and main", syms)
	}

	hover, err := m.Hover(ctx, mainPath, 4, 17)
	if err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if strings.TrimSpace(hover) == "" {
		t.Fatal("expected hover text for string concatenation")
	}

	auto := m.AutoDiagnose(ctx, dir, []string{mainPath})
	if auto == "" || !strings.Contains(auto, "LSP diagnostics") {
		t.Fatalf("AutoDiagnose did not attach diagnostics: %q", auto)
	}
	// Files outside a project marker are skipped by auto mode.
	looseDir := t.TempDir()
	loose := filepath.Join(looseDir, "loose.go")
	if err := os.WriteFile(loose, []byte("package main\nfunc main(){ _ = nope }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.AutoDiagnose(ctx, looseDir, []string{loose}); got != "" {
		t.Fatalf("AutoDiagnose should skip files outside a project root: %q", got)
	}
}

func symbolsContain(syms []Symbol, name string) bool {
	for _, s := range syms {
		if s.Name == name || symbolsContain(s.Children, name) {
			return true
		}
	}
	return false
}

func TestPathURIHelpers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a b.go")
	uri := pathToURI(path)
	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("uri = %q", uri)
	}
	if got := pathFromURI(uri); filepath.Clean(got) != filepath.Clean(path) {
		t.Fatalf("round trip = %q, want %q", got, path)
	}
}
