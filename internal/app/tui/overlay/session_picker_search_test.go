package overlay

import (
	"errors"
	"strings"
	"testing"

	"github.com/genai-io/tui-go"
	"github.com/genai-io/tui-go/ansi"
	"github.com/genai-io/tui-go/term"
	"github.com/genai-io/tui-go/theme"
)

func typePickerQuery(p *SessionPicker, query string) {
	for _, r := range query {
		p.HandleKey(term.KeyEvent{Code: term.KeyRune, Rune: r})
	}
}

func pickerPlain(p *SessionPicker, width int) string {
	ctx := tui.RenderContext{Theme: theme.DefaultDark(), Viewport: term.Size{Width: 160, Height: 40}}
	return ansi.Strip(strings.Join(p.Render(ctx, width).Rows, "\n"))
}

func TestSessionPickerContentSearchFiltersAndShowsSnippets(t *testing.T) {
	items := []SessionItem{
		{ID: "alpha", Title: "Needle guide"},
		{ID: "beta", Title: "Beta notes"},
	}
	pending := map[string]func([]SessionMatch, error){}
	p := NewSessionPicker(items, SessionPickerOptions{
		SearchContent: func(query string, onReady func([]SessionMatch, error)) {
			pending[query] = onReady
		},
	})
	p.SetFocused(true)
	typePickerQuery(p, "needle")
	if !p.searching || !strings.Contains(pickerPlain(p, 150), "searching…") {
		t.Fatal("searching state not shown while the scan runs")
	}
	// A title match stays visible before content results arrive.
	if len(p.filtered) != 1 || p.filtered[0].ID != "alpha" {
		t.Fatalf("title filter = %+v", p.filtered)
	}
	pending["needle"]([]SessionMatch{{ID: "beta", Snippets: []string{"…the needle is here…"}}}, nil)
	if p.searching || len(p.filtered) != 2 {
		t.Fatalf("content filter = %+v searching=%v", p.filtered, p.searching)
	}
	view := pickerPlain(p, 150)
	if !strings.Contains(view, "the needle is here") || !strings.Contains(view, "Needle guide") || !strings.Contains(view, "Beta notes") {
		t.Fatalf("rows missing snippets or title match:\n%s", view)
	}
	// An answer for a superseded query must not replace the current rows.
	pending["needl"]([]SessionMatch{{ID: "alpha", Snippets: []string{"stale"}}}, nil)
	if len(p.filtered) != 2 || strings.Contains(pickerPlain(p, 150), "stale") {
		t.Fatal("stale content result was applied")
	}
}

func TestSessionPickerContentSearchErrorKeepsList(t *testing.T) {
	p := NewSessionPicker([]SessionItem{{ID: "alpha", Title: "Alpha notes"}}, SessionPickerOptions{
		SearchContent: func(_ string, onReady func([]SessionMatch, error)) {
			onReady(nil, errors.New("scan failed"))
		},
	})
	p.SetFocused(true)
	typePickerQuery(p, "x")
	if p.searching {
		t.Fatal("error left the picker searching")
	}
	if len(p.filtered) != 0 {
		t.Fatalf("unexpected matches: %+v", p.filtered)
	}
	view := pickerPlain(p, 150)
	if !strings.Contains(view, "Content search failed: scan failed") || !strings.Contains(view, "No saved sessions match the filter.") {
		t.Fatalf("error state not rendered:\n%s", view)
	}
	// Clearing the query restores the full list and drops the error.
	p.HandleKey(term.KeyEvent{Code: term.KeyEscape})
	if len(p.filtered) != 1 || strings.Contains(pickerPlain(p, 150), "Content search failed") {
		t.Fatalf("clearing query did not restore the list: %+v", p.filtered)
	}
}
