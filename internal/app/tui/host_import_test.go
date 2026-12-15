package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/infra/secret"
)

func writeImportTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHostImportCommandPickerDryRunAndApply(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)

	h, ht := newTestHost(t, 100, 32)
	project := h.cwd
	writeImportTestFile(t, filepath.Join(project, ".claude", "commands", "review.md"), `---
description: Review the working tree
argument-hint: <focus>
---
Review $ARGUMENTS carefully.
`)
	writeImportTestFile(t, filepath.Join(project, ".claude", "agents", "helper.md"), `---
name: helper
description: Local helper
tools: Read, Bash
permissionMode: plan
---
Help inspect the code.
`)

	// Bare /import opens the source picker with live counts.
	h.Submit("/import")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Import Setup") || !strings.Contains(screen, "Claude Code") || !strings.Contains(screen, "OpenCode") {
		t.Fatalf("source picker missing expected content:\n%s", screen)
	}
	h.dismissOverlay()

	// Dry run plans and reports files without writing them.
	h.Submit("/import claude --scope project --dry-run")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Import dry run") || !strings.Contains(screen, "Would write") {
		t.Fatalf("dry-run notice missing:\n%s", screen)
	}
	commandPath := filepath.Join(project, ".san", "commands", "review.md")
	if _, err := os.Stat(commandPath); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote %s: %v", commandPath, err)
	}

	// Applying converts assets and reloads extension catalogs immediately.
	h.Submit("/import claude --scope project")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Wrote") || !strings.Contains(screen, "review.md") {
		t.Fatalf("apply notice missing:\n%s", screen)
	}
	data, err := os.ReadFile(commandPath)
	if err != nil {
		t.Fatalf("imported command missing: %v", err)
	}
	if !strings.Contains(string(data), "Review $ARGUMENTS carefully.") {
		t.Fatalf("imported command = %q", data)
	}
	if _, ok := h.commands.LookupPromptCommand("review"); !ok {
		t.Fatalf("command registry was not reloaded after import")
	}
	agentPath := filepath.Join(project, ".san", "agents", "helper.md")
	agentData, err := os.ReadFile(agentPath)
	if err != nil {
		t.Fatalf("imported agent missing: %v", err)
	}
	if !strings.Contains(string(agentData), "mode: explore") || !strings.Contains(string(agentData), "Help inspect the code.") {
		t.Fatalf("imported agent = %q", agentData)
	}

	// A repeated import is idempotent and reports nothing new.
	h.Submit("/import claude --scope project")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "nothing new") {
		t.Fatalf("repeat import should be a no-op:\n%s", screen)
	}

	// Invalid options show usage instead of writing.
	h.Submit("/import --scope bogus")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "unknown scope") || !strings.Contains(screen, "Usage: /import") {
		t.Fatalf("invalid import option notice missing:\n%s", screen)
	}
}
