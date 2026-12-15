package input

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLegacyImportFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyImportCommandAppliesDryRunsAndReloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "repo")
	writeLegacyImportFile(t, filepath.Join(project, ".claude", "commands", "ship.md"), `---
description: Ship it
---
Ship $ARGUMENTS now.
`)

	reloads := 0
	ctrl := NewSlashCommandController(SlashCommandEnv{
		Cwd: project,
		ReloadAfterImport: func() error {
			reloads++
			return nil
		},
	})

	// Dry run reports the plan without writing or reloading.
	result, _, handled := ctrl.Execute(context.Background(), "/import claude --scope project --dry-run")
	if !handled || strings.HasPrefix(result, "Error:") {
		t.Fatalf("dry-run handled=%v result=%q", handled, result)
	}
	if !strings.Contains(result, "Import dry run") || !strings.Contains(result, "Would write") {
		t.Fatalf("dry-run result = %q", result)
	}
	dest := filepath.Join(project, ".san", "commands", "ship.md")
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote %s: %v", dest, err)
	}
	if reloads != 0 {
		t.Fatalf("dry run triggered %d reload(s)", reloads)
	}

	// Apply writes converted files and calls ReloadAfterImport once.
	result, _, handled = ctrl.Execute(context.Background(), "/import claude --scope project")
	if !handled || strings.HasPrefix(result, "Error:") {
		t.Fatalf("apply handled=%v result=%q", handled, result)
	}
	if !strings.Contains(result, "Wrote") || !strings.Contains(result, "ship.md") {
		t.Fatalf("apply result = %q", result)
	}
	if reloads != 1 {
		t.Fatalf("reloads = %d, want 1", reloads)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("imported command missing: %v", err)
	}
	if !strings.Contains(string(data), "Ship $ARGUMENTS now.") {
		t.Fatalf("imported command = %q", data)
	}

	// Usage error is reported as a notice, not an error.
	result, _, handled = ctrl.Execute(context.Background(), "/import --scope nope")
	if !handled || strings.HasPrefix(result, "Error:") {
		t.Fatalf("invalid option handled=%v result=%q", handled, result)
	}
	if !strings.Contains(result, "unknown scope") || !strings.Contains(result, "Usage: /import") {
		t.Fatalf("invalid option result = %q", result)
	}

	// Reload callback is optional.
	bare := NewSlashCommandController(SlashCommandEnv{Cwd: project})
	result, _, handled = bare.Execute(context.Background(), "/import claude --scope project")
	if !handled || strings.HasPrefix(result, "Error:") {
		t.Fatalf("repeat import handled=%v result=%q", handled, result)
	}
	if !strings.Contains(result, "nothing new") {
		t.Fatalf("repeat import result = %q", result)
	}
}
