package overlay

import (
	"strings"

	"github.com/genai-io/tui-go"
	"github.com/genai-io/tui-go/ansi"
	"github.com/genai-io/tui-go/term"
)

// TextPrompt is a docked single-line text input used for direct prompts (for
// example, prompting a selected subagent). Unlike SecretPrompt it renders the
// typed text unmasked.
type TextPrompt struct {
	tui.Cache
	title    string
	hint     string
	buf      []rune
	focused  bool
	onSubmit func(value string, ok bool)
}

// NewTextPrompt creates a text prompt with an optional hint shown under input.
func NewTextPrompt(title, hint string, onSubmit func(value string, ok bool)) *TextPrompt {
	return NewTextPromptWithValue(title, hint, "", onSubmit)
}

// NewTextPromptWithValue creates a text prompt prefilled with value.
func NewTextPromptWithValue(title, hint, value string, onSubmit func(value string, ok bool)) *TextPrompt {
	return &TextPrompt{
		title:    strings.TrimSpace(title),
		hint:     strings.TrimSpace(hint),
		buf:      []rune(value),
		onSubmit: onSubmit,
	}
}

func (t *TextPrompt) Focused() bool { return t.focused }
func (t *TextPrompt) SetFocused(f bool) {
	t.focused = f
	t.Invalidate()
}

func (t *TextPrompt) HandlePaste(e term.PasteEvent) tui.KeyResult {
	clean := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(e.Text))
	if clean == "" {
		return tui.KeyResult{Handled: true}
	}
	t.buf = append(t.buf, []rune(clean)...)
	t.Invalidate()
	return tui.KeyResult{Handled: true, Render: true}
}

func (t *TextPrompt) HandleKey(k term.KeyEvent) tui.KeyResult {
	switch k.Code {
	case term.KeyEnter:
		val := strings.TrimSpace(string(t.buf))
		t.buf = nil
		if t.onSubmit != nil {
			t.onSubmit(val, true)
		}
		return tui.KeyResult{Handled: true, Render: true}
	case term.KeyEscape:
		t.buf = nil
		if t.onSubmit != nil {
			t.onSubmit("", false)
		}
		return tui.KeyResult{Handled: true, Render: true}
	case term.KeyBackspace:
		if len(t.buf) > 0 {
			t.buf = t.buf[:len(t.buf)-1]
			t.Invalidate()
		}
		return tui.KeyResult{Handled: true, Render: true}
	case term.KeyRune:
		if k.Mod.Has(term.ModCtrl) && !k.Mod.Has(term.ModAlt) && k.Rune == 'c' {
			t.buf = nil
			if t.onSubmit != nil {
				t.onSubmit("", false)
			}
			return tui.KeyResult{Handled: true, Render: true}
		}
		if !k.Mod.Has(term.ModCtrl) && !k.Mod.Has(term.ModAlt) {
			t.buf = append(t.buf, k.Rune)
			t.Invalidate()
			return tui.KeyResult{Handled: true, Render: true}
		}
	}
	return tui.KeyResult{Handled: true}
}

func (t *TextPrompt) Render(ctx tui.RenderContext, width int) tui.Lines {
	return t.Cache.Render(ctx, width, func(cols int) []string {
		th := ctx.ThemeOrDefault()
		contentW := max(1, cols-4)
		title := t.title
		if title == "" {
			title = "Prompt"
		}
		value := clipInputTail(string(t.buf), max(1, contentW-3))
		cursor := ""
		if t.focused {
			cursor = ansi.CursorMarker + ansi.SoftCursor(" ")
		}
		hint := t.hint
		if hint == "" {
			hint = "Enter send · Esc cancel"
		}
		return []string{
			"",
			"  " + th.Fg(th.Accent, "❭ ") + th.Style().Fg(th.TextBright).Bold().Render(ansi.Truncate(title, max(1, contentW-2), "…")),
			"  " + th.Fg(th.Accent, "❭ ") + th.Fg(th.TextBright, value) + cursor,
			"  " + th.Fg(th.Muted, ansi.Truncate(hint, contentW, "…")),
			"",
		}
	})
}
