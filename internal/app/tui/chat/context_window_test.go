package chat

import (
	"strings"
	"testing"

	oldchat "github.com/genai-io/san/internal/app/tuilegacy/chat"
	"github.com/genai-io/tui-go/ansi"
)

func TestRenderContextWindowCard(t *testing.T) {
	u := oldchat.ContextUsage{
		ModelName:     "demo-model",
		ContextWindow: 1_420_000,
		ContextBudget: 1_350_000,
		ContextTokens: 852_000,
		SystemPrompt:  14_000,
		Tools:         42_000,
		MCPTools:      400,
		Messages:      800_000,
	}
	rows := RenderContextWindow(u, 80, DarkTheme())
	plain := ansi.Strip(strings.Join(rows, "\n"))
	for _, want := range []string{
		"Context",
		"60%", "852K",
		"System prompt", "System tools", "MCP tools", "Messages", "Free space", "Buffer",
		"<1%",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("context window missing %q:\n%s", want, plain)
		}
	}
	// The meter is a rounded segmented bar: block glyphs with distinct color
	// runs in the styled output.
	styled := strings.Join(rows, "\n")
	if !strings.Contains(styled, "▐") || !strings.Contains(styled, "▌") {
		t.Fatalf("context meter is not rounded:\n%s", styled)
	}
	if strings.Count(styled, "\x1b[") < 6 {
		t.Fatalf("context meter/legend lacks color styling:\n%q", styled)
	}
	// Legend token rows share a right edge.
	tokenCol := -1
	for _, line := range rows {
		clean := ansi.Strip(line)
		if !strings.Contains(clean, "Free space") && !strings.Contains(clean, "Buffer") && !strings.Contains(clean, "Messages") {
			continue
		}
		if w := ansi.Width(clean); w > 80 {
			t.Fatalf("row overflowed 80 columns (%d): %q", w, clean)
		}
		fields := strings.Fields(clean)
		if len(fields) == 0 {
			continue
		}
		end := strings.LastIndex(clean, fields[len(fields)-1])
		if tokenCol == -1 {
			tokenCol = end + len(fields[len(fields)-1])
		} else if end+len(fields[len(fields)-1]) != tokenCol {
			t.Fatalf("legend token column not aligned:\n%s", plain)
		}
	}
}
