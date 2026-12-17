package tui

import (
	"bytes"
	"sync"

	"github.com/charmbracelet/colorprofile"
	"github.com/genai-io/tui-go/term"
	tuigoTheme "github.com/genai-io/tui-go/theme"
)

// colorProfileTerminal downgrades truecolor SGR sequences emitted by embedded
// renderers (lipgloss-based tool cards, diffs, markdown) to the terminal's
// detected color profile before writing. tui-go styles already honor the
// profile, but lipgloss always writes 24-bit codes in Style.Render; terminals
// without truecolor support (for example Apple Terminal) would otherwise parse
// the RGB numbers as separate SGR attributes and corrupt backgrounds and text.
type colorProfileTerminal struct {
	term.Terminal
	profile colorprofile.Profile
	mu      sync.Mutex
}

func newColorProfileTerminal(base term.Terminal) term.Terminal {
	if base == nil {
		base = term.NewTTY()
	}
	return newColorProfileTerminalWithProfile(base, terminalColorProfile())
}

func newColorProfileTerminalWithProfile(base term.Terminal, profile colorprofile.Profile) term.Terminal {
	if base == nil {
		return nil
	}
	if profile == colorprofile.TrueColor {
		return base
	}
	return &colorProfileTerminal{Terminal: base, profile: profile}
}

func terminalColorProfile() colorprofile.Profile {
	switch tuigoTheme.DetectProfile() {
	case tuigoTheme.ProfileTrueColor:
		return colorprofile.TrueColor
	case tuigoTheme.ProfileANSI256:
		return colorprofile.ANSI256
	case tuigoTheme.ProfileANSI16:
		return colorprofile.ANSI
	default:
		return colorprofile.ASCII
	}
}

func (t *colorProfileTerminal) Write(p []byte) (int, error) {
	if t.profile == colorprofile.TrueColor {
		return t.Terminal.Write(p)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var buf bytes.Buffer
	writer := colorprofile.Writer{Forward: &buf, Profile: t.profile}
	if _, err := writer.Write(p); err != nil {
		return 0, err
	}
	if _, err := t.Terminal.Write(buf.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}
