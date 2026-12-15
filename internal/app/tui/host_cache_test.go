package tui

import (
	"strings"
	"testing"

	"github.com/genai-io/san/internal/contextpack"
)

func TestContextCacheCommandRendersTelemetry(t *testing.T) {
	h, ht := newTestHost(t, 100, 30)
	h.cacheUsage = contextpack.Usage{
		InputTokens:      500,
		CacheReadTokens:  140_000,
		CacheWriteTokens: 1_000,
	}
	h.Submit("/context cache")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Context cache") {
		t.Fatalf("screen missing cache heading:\n%s", screen)
	}
	if !strings.Contains(screen, "cache hit 98.9%") {
		t.Fatalf("screen missing cache hit ratio:\n%s", screen)
	}
}

func TestContextCacheCommandWithoutTurn(t *testing.T) {
	h, ht := newTestHost(t, 100, 30)
	h.Submit("/context cache")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "No completed turn yet") {
		t.Fatalf("screen missing empty cache state:\n%s", screen)
	}
}
