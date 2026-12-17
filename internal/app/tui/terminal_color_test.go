package tui

import (
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/genai-io/tui-go/term"
)

type captureTerminal struct {
	term.Terminal
	mu     sync.Mutex
	writes []string
}

func (c *captureTerminal) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.writes = append(c.writes, string(p))
	c.mu.Unlock()
	return c.Terminal.Write(p)
}

func TestColorProfileTerminalDownsamplesTrueColorSGR(t *testing.T) {
	base := &captureTerminal{Terminal: term.NewHeadless(80, 24)}
	wrapped := newColorProfileTerminalWithProfile(base, colorprofile.ANSI256)
	input := "  \x1b[38;2;245;155;155;48;2;46;29;38m   1 - old line\x1b[m\n"
	if _, err := wrapped.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	base.mu.Lock()
	out := strings.Join(base.writes, "")
	base.mu.Unlock()
	if strings.Contains(out, "38;2;") || strings.Contains(out, "48;2;") {
		t.Fatalf("ANSI256 output still contains truecolor sequences: %q", out)
	}
	if !strings.Contains(out, "38;5;") || !strings.Contains(out, "48;5;") {
		t.Fatalf("ANSI256 output missing indexed colors: %q", out)
	}
	if !strings.Contains(out, "old line") {
		t.Fatalf("text lost in downsample: %q", out)
	}
}

func TestColorProfileTerminalTrueColorPassThrough(t *testing.T) {
	base := &captureTerminal{Terminal: term.NewHeadless(80, 24)}
	wrapped := newColorProfileTerminalWithProfile(base, colorprofile.TrueColor)
	input := "\x1b[38;2;245;155;155mold\x1b[m"
	if _, err := wrapped.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	base.mu.Lock()
	out := strings.Join(base.writes, "")
	base.mu.Unlock()
	if out != input {
		t.Fatalf("truecolor pass-through changed output: %q", out)
	}
}
