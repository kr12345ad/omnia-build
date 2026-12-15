package fs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAutoEngagesLSPDiagnostics(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/autolsp\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(dir, "main.go")
	res := (&WriteTool{}).ExecuteApproved(context.Background(), map[string]any{
		"file_path": filePath,
		"content":   "package main\n\nfunc main() {\n\t_ = undefinedAutoSymbol\n}\n",
	}, dir)
	if !res.Success {
		t.Fatalf("write failed: %s", res.FormatForLLM())
	}
	if !strings.Contains(res.Output, "LSP diagnostics:") || !strings.Contains(res.Output, "undefinedAutoSymbol") {
		t.Fatalf("auto LSP diagnostics missing:\n%s", res.Output)
	}
}
