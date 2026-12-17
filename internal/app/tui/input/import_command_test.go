package input

import (
	"context"
	"database/sql"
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

func TestLegacyImportCommandSessionsCurrent(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "repo")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("OPENCODE_SESSION_ID", "ses_legacy")
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE session_v2 (id text PRIMARY KEY, title text, directory text, time_created integer NOT NULL, time_updated integer NOT NULL)`,
		`CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL)`,
		`INSERT INTO session_v2 VALUES ('ses_legacy', 'Legacy Session', '/elsewhere', 1700000000000, 1700000100000)`,
		`INSERT INTO session_message VALUES ('m1', 'ses_legacy', 'user', 1, 1700000001000, 1700000001000, '{"text":"legacy hello"}')`,
		`INSERT INTO session_message VALUES ('m2', 'ses_legacy', 'assistant', 2, 1700000002000, 1700000002000, '{"model":{"id":"m","providerID":"p"},"content":[{"type":"text","text":"legacy answer"}]}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("fixture: %v", err)
		}
	}
	_ = db.Close()

	ctrl := NewSlashCommandController(SlashCommandEnv{Cwd: project})
	result, _, handled := ctrl.Execute(context.Background(), "/import opencode --sessions --current")
	if !handled || strings.Contains(result, "Error:") {
		t.Fatalf("session import handled=%v result=%q", handled, result)
	}
	if !strings.Contains(result, "Sessions: 1 imported") || !strings.Contains(result, "Use /resume") {
		t.Fatalf("legacy session result = %q", result)
	}
	result, _, handled = ctrl.Execute(context.Background(), "/import opencode --sessions --current")
	if !handled || !strings.Contains(result, "0 imported, 1 skipped") {
		t.Fatalf("legacy repeat result = %q", result)
	}
}
