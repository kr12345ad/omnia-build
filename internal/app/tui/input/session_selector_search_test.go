package input

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func selectorContentSession(t *testing.T, store *session.Store, id, text string) {
	t.Helper()
	opened, err := store.Create(t.Context(), session.CreateOptions{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.AcceptInput(t.Context(), ai.Message{ID: "m-" + id, Role: ai.RoleUser, Content: ai.TextContent(text)}, nil); err != nil {
		t.Fatal(err)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
}

// resumeSelector opens the selector and drains its listing command.
func resumeSelector(t *testing.T, store *session.Store) *SessionState {
	t.Helper()
	state := &SessionState{Selector: NewSessionSelector()}
	cmd, err := state.Selector.EnterSelect(80, 24, store, "/workspace")
	if err != nil || cmd == nil {
		t.Fatalf("EnterSelect: %v", err)
	}
	if _, ok := UpdateSession(PanelContext{}, state, cmd()); !ok {
		t.Fatal("listing result was not routed")
	}
	return state
}

// typeSessionQuery types text one rune at a time and runs debounce and scan.
func typeSessionQuery(t *testing.T, state *SessionState, text string) {
	t.Helper()
	for _, r := range text {
		cmd := state.Selector.HandleKeypress(tea.KeyPressMsg{Code: r, Text: string(r)})
		if cmd == nil {
			continue
		}
		search, ok := UpdateSession(PanelContext{}, state, cmd())
		if !ok || search == nil {
			continue
		}
		UpdateSession(PanelContext{}, state, search())
	}
}

func TestSessionSelectorFiltersByContentAndShowsSnippets(t *testing.T) {
	previous := sessionSearchDebounce
	sessionSearchDebounce = 0
	t.Cleanup(func() { sessionSearchDebounce = previous })

	store := selectorStore(t)
	selectorContentSession(t, store, "by-content", "the flux capacitor notes")
	selectorContentSession(t, store, "by-title", "unrelated body")
	if err := store.SetAttrs(t.Context(), "by-title", session.AttrsPatch{Title: session.SetField("Kubernetes guide")}); err != nil {
		t.Fatal(err)
	}
	state := resumeSelector(t, store)

	cmd := state.Selector.HandleKeypress(tea.KeyPressMsg{Code: 'c', Text: "capacitor"})
	if cmd == nil {
		t.Fatal("typing did not schedule a content search")
	}
	if !strings.Contains(state.Selector.Render(), "searching…") {
		t.Fatal("searching state not shown before the scan finishes")
	}
	search, _ := UpdateSession(PanelContext{}, state, cmd())
	if search == nil {
		t.Fatal("debounce did not start the scan")
	}
	UpdateSession(PanelContext{}, state, search())
	if len(state.Selector.filtered) != 1 || state.Selector.filtered[0].SessionID != "by-content" {
		t.Fatalf("content filter = %+v", state.Selector.filtered)
	}
	if view := state.Selector.Render(); !strings.Contains(view, "flux capacitor") {
		t.Fatalf("snippet missing from row:\n%s", view)
	}

	// Title matches survive a content scan that knows nothing about them.
	typeSessionQuery(t, state, "zzz")
	state.Selector.nav.Search = ""
	state.Selector.updateFilter()
	typeSessionQuery(t, state, "kubernetes")
	if len(state.Selector.filtered) != 1 || state.Selector.filtered[0].SessionID != "by-title" {
		t.Fatalf("title match lost: %+v", state.Selector.filtered)
	}
}

func TestSessionSelectorContentSearchErrorKeepsTitleFilter(t *testing.T) {
	previous := sessionSearchDebounce
	sessionSearchDebounce = 0
	t.Cleanup(func() { sessionSearchDebounce = previous })

	store := selectorStore(t)
	selectorContentSession(t, store, "notes", "body")
	if err := store.SetAttrs(t.Context(), "notes", session.AttrsPatch{Title: session.SetField("Deploy notes")}); err != nil {
		t.Fatal(err)
	}
	state := resumeSelector(t, store)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	typeSessionQuery(t, state, "deploy")
	if state.Selector.searchErr == nil {
		t.Fatal("closed store did not report a search error")
	}
	if len(state.Selector.filtered) != 1 || state.Selector.filtered[0].SessionID != "notes" {
		t.Fatalf("title filter dropped on error: %+v", state.Selector.filtered)
	}
	if view := state.Selector.Render(); !strings.Contains(view, "content search failed") {
		t.Fatalf("error state not shown:\n%s", view)
	}
}

func TestSessionSelectorClearingQueryDropsContentMatches(t *testing.T) {
	previous := sessionSearchDebounce
	sessionSearchDebounce = 0
	t.Cleanup(func() { sessionSearchDebounce = previous })

	store := selectorStore(t)
	selectorContentSession(t, store, "one", "needle in the haystack")
	state := resumeSelector(t, store)
	typeSessionQuery(t, state, "needle")
	if len(state.Selector.filtered) != 1 {
		t.Fatalf("content filter = %+v", state.Selector.filtered)
	}
	// Esc clears the search box, its snippets and its content matches.
	state.Selector.HandleKeypress(tea.KeyPressMsg{Code: tea.KeyEscape})
	if state.Selector.nav.Search != "" || state.Selector.snippets != nil || len(state.Selector.filtered) != 1 {
		t.Fatalf("cleared selector kept stale search state: %+v", state.Selector)
	}
}
