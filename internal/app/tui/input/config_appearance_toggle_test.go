package input

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/genai-io/san/internal/setting"
)

func TestAppearanceStatusBarsCompactLayout(t *testing.T) {
	p := newAppearancePanel(nil)
	p.Enter()
	var bars []appearanceOption
	for _, opt := range p.options {
		if isAppearanceBar(opt) {
			bars = append(bars, opt)
		}
	}
	if len(bars) != 1 || bars[0].kind != kindContextBar {
		t.Fatal("the status bar region must contain exactly the context usage control")
	}
	for _, width := range []int{40, 70, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			row := renderBarToggle(bars[0], true, width)
			plain := ansi.Strip(row)
			if lipgloss.Width(row) > width || strings.ContainsAny(row, "\r\n") {
				t.Fatalf("toggle must stay on one bounded row: %q", plain)
			}
			if strings.Contains(plain, "Git") {
				t.Fatalf("git bar option must be removed: %q", plain)
			}
		})
	}
	body := ansi.Strip(p.Render(100, 40))
	if strings.Count(body, "STATUS BAR") != 1 || strings.Contains(body, "CONTEXT BAR") || strings.Contains(body, "GIT BAR") || strings.Contains(body, "Git information") {
		t.Fatalf("redundant status bar sections in Appearance: %q", body)
	}
}

func TestAppearanceBarPreviewDoesNotChangeOtherPreference(t *testing.T) {
	contextOn := true
	p := newAppearancePanel(setting.New(&setting.Data{ContextBar: &contextOn}))
	p.Enter()
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown}) // Auto -> Context usage
	if p.options[p.cursor].kind != kindContextBar || !p.options[p.cursor].barOn {
		t.Fatal("context toggle did not load the saved On value")
	}
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyLeft})
	if !p.Dirty() || !p.barBaseline {
		t.Fatal("preview must not mutate the persisted baseline")
	}
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyDown}) // Context usage -> thinking Full
	if p.options[p.cursor].kind != kindThinkingDisplay || p.Dirty() {
		t.Fatal("context preview leaked into the next preference")
	}
	if !strings.Contains(ansi.Strip(p.HintLine()), "↑/↓") {
		t.Fatal("radio hint must advertise navigation")
	}
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if !p.options[p.cursor].barOn || p.Dirty() {
		t.Fatal("returning to a row must show its saved value, not an abandoned preview")
	}
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp}) // Context usage -> Auto
	cursor := p.cursor
	p.HandleKey(tea.KeyPressMsg{Code: tea.KeyRight})
	if p.cursor != cursor || p.Dirty() {
		t.Fatal("toggle keys must not affect radio choices")
	}
}

func TestAppearanceContextBarVisibleOnOpen(t *testing.T) {
	for _, theme := range []string{"dark", "light", "auto"} {
		popup := NewSettingsSelector(setting.New(&setting.Data{Theme: theme}))
		popup.Enter(80, 24)
		frame := popup.Render()
		plain := ansi.Strip(frame)
		if !strings.Contains(plain, "Context usage") {
			t.Fatalf("theme %s: Context usage is hidden on first open", theme)
		}
		if strings.Contains(plain, "Git information") {
			t.Fatalf("theme %s: removed Git information row still rendered", theme)
		}
		if lipgloss.Height(frame) > 24 || lipgloss.Width(frame) > 80 {
			t.Fatalf("theme %s: panel exceeds the terminal", theme)
		}
		p := popup.ActivePanel().(*appearancePanel)
		for p.cursor < len(p.options)-1 && p.options[p.cursor].kind != kindContextBar {
			popup.HandleKeypress(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		if p.options[p.cursor].kind != kindContextBar {
			t.Fatal("Context usage row is missing")
		}
		hint := popup.renderHint(popup.ActivePanel().HintLine())
		if strings.Contains(hint, "\n") || lipgloss.Width(hint) > popup.innerWidth() {
			t.Fatalf("toggle hint would wrap: %q", ansi.Strip(hint))
		}
	}
}

func TestAppearanceRadioDescriptionsAlign(t *testing.T) {
	column := -1
	for _, label := range []string{"Dark", "Light", "Auto", "Full", "Collapsed", "Hidden"} {
		row := ansi.Strip(renderRadioRow(label, "DESCRIPTION", false, false))
		start := strings.Index(row, "DESCRIPTION")
		got := lipgloss.Width(row[:start])
		if column < 0 {
			column = got
		} else if got != column {
			t.Fatalf("%s description starts at %d, want %d", label, got, column)
		}
	}
}

func TestAppearanceBodyRecordsPositions(t *testing.T) {
	p := newAppearancePanel(nil)
	p.Enter()
	for i, opt := range p.options {
		p.cursor = i
		body := p.renderBody(70)
		if row := ansi.Strip(body.lines[body.cursorRow]); !strings.Contains(row, opt.label) || !strings.HasPrefix(row, "▎ ") {
			t.Fatalf("cursor metadata does not point to %s: %q", opt.label, row)
		}
		if heading := ansi.Strip(body.lines[body.sectionRow]); !strings.HasPrefix(heading, opt.section) {
			t.Fatalf("section metadata does not point to %s: %q", opt.section, heading)
		}
		if len(body.errors) != 0 {
			t.Fatal("body recorded error rows without a save error")
		}
	}
	p.saveErr = errors.New("save failed")
	body := p.renderBody(70)
	if !strings.Contains(ansi.Strip(strings.Join(body.errors, "\n")), "save failed") {
		t.Fatal("save error is not recorded separately for pinning")
	}
	if strings.Contains(strings.Join(body.lines, "\n"), "save failed") {
		t.Fatal("save error leaked into the scrollable option rows")
	}
}
