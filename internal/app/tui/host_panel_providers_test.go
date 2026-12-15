package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/llm"
)

func TestProvidersPanelOpenAndImportSmoke(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCODE_AUTH_CONTENT", "")
	h, ht := newTestHost(t, 100, 34)

	// Opening /providers lists registered providers with the rounded card.
	h.Submit("/providers")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Providers") || !strings.Contains(screen, "Anthropic") {
		t.Fatalf("providers panel missing providers:\n%s", screen)
	}
	h.dismissOverlay()

	// A project OpenCode config with enabled_providers narrows the import to
	// one custom provider so the test does not mutate the registry with the
	// whole embedded catalog.
	config := `{
		"enabled_providers": ["test-import"],
		"provider": {
			"test-import": {
				"name": "Test Import",
				"npm": "@ai-sdk/openai-compatible",
				"api": "http://127.0.0.1:9/v1",
				"models": {
					"test-model": {
						"name": "Test Model",
						"tool_call": true,
						"limit": {"context": 128000, "output": 8192}
					}
				}
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(h.cwd, "opencode.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { llm.Unregister("test-import", llm.AuthAPIKey) })

	// /providers import completes through the engine loop, which delivers the
	// background callback to the UI goroutine and reopens the panel.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.Engine().Run(ctx) }()
	defer func() {
		cancel()
		h.Engine().Stop()
		<-done
	}()

	h.Submit("/providers import")
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen = strings.Join(ht.ScreenLines(), "\n")
		if strings.Contains(screen, "Test Import") && strings.Contains(screen, "Providers") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("providers import did not reopen panel with imported provider:\n%s", screen)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := llm.GetMeta("test-import", llm.AuthAPIKey); !ok {
		t.Fatal("test-import provider was not registered")
	}
}
