package overlay

import (
	"strings"
	"testing"

	"github.com/genai-io/tui-go/term"
)

func TestListPanelSearchTextTokenizedAndNavigationHelpers(t *testing.T) {
	rows := []ListRow{
		{ID: "alpha", Name: "Alpha", Meta: "Node.js", Description: "first", SearchText: "alpha hidden-token python", Tab: 0},
		{ID: "beta", Name: "Beta", Meta: "Python", Description: "second", Tab: 0},
		{ID: "local", Name: "Local", Tab: 1},
	}
	panel := NewListPanel(rows, ListPanelOptions{
		Glyph:          "◈",
		Title:          "Search",
		Tabs:           []string{"All", "Installed"},
		Searchable:     true,
		MatchAllTokens: true,
	})

	panel.SetQuery("hidden-token python")
	if panel.Query() != "hidden-token python" {
		t.Fatalf("Query() = %q", panel.Query())
	}
	got := renderPlain(panel, 90, 24)
	if !strings.Contains(got, "Alpha") || strings.Contains(got, "Beta") {
		t.Fatalf("tokenized SearchText filter wrong:\n%s", got)
	}

	panel.SetQuery("")
	if !panel.SelectID("beta") {
		t.Fatal("SelectID(beta) returned false")
	}
	panel.HandleKey(term.KeyEvent{Code: term.KeyEnter})
	// Selection is internal; verify switching tabs and selecting rows still works.
	panel.SetActiveTab(1)
	if panel.ActiveTab() != 1 {
		t.Fatalf("ActiveTab() = %d, want 1", panel.ActiveTab())
	}
	got = renderPlain(panel, 90, 24)
	if !strings.Contains(got, "Local") || strings.Contains(got, "Alpha") {
		t.Fatalf("SetActiveTab(1) filter wrong:\n%s", got)
	}
	if panel.SelectID("alpha") {
		t.Fatal("SelectID should only find visible rows in the active tab")
	}
	if !panel.SelectID("local") {
		t.Fatal("SelectID(local) returned false on Installed tab")
	}

	// Page/Home/End navigation moves through large lists without wrapping.
	many := make([]ListRow, 30)
	for i := range many {
		many[i] = ListRow{ID: "row-" + string(rune('a'+i%26)) + string(rune('0'+i/26)), Name: "Row " + string(rune('a'+i%26))}
	}
	navigation := NewListPanel(many, ListPanelOptions{Title: "Many"})
	navigation.SetFocused(true)
	_ = renderPlain(navigation, 80, 14)
	navigation.HandleKey(term.KeyEvent{Code: term.KeyPgDown})
	if navigation.selected == 0 {
		t.Fatal("PgDown did not move selection")
	}
	navigation.HandleKey(term.KeyEvent{Code: term.KeyHome})
	if navigation.selected != 0 {
		t.Fatalf("Home selected %d, want 0", navigation.selected)
	}
	navigation.HandleKey(term.KeyEvent{Code: term.KeyEnd})
	if navigation.selected != len(many)-1 {
		t.Fatalf("End selected %d, want %d", navigation.selected, len(many)-1)
	}
	navigation.HandleKey(term.KeyEvent{Code: term.KeyPgUp})
	if navigation.selected >= len(many)-1 || navigation.selected < 0 {
		t.Fatalf("PgUp selected %d", navigation.selected)
	}
}

func TestPromptValueConstructors(t *testing.T) {
	text := NewTextPromptWithValue("Title", "Hint", "hello", nil)
	text.SetFocused(true)
	rawText := renderPlain(text, 60, 12)
	if !strings.Contains(rawText, "hello") || !strings.Contains(rawText, "Title") || !strings.Contains(rawText, "Hint") {
		t.Fatalf("prefilled TextPrompt render missing content:\n%s", rawText)
	}

	secret := NewSecretPromptWithValue("Token", "super-secret", nil)
	secret.SetFocused(true)
	rawSecret := renderPlain(secret, 60, 12)
	if strings.Contains(rawSecret, "super-secret") {
		t.Fatalf("SecretPrompt leaked plaintext value:\n%s", rawSecret)
	}
	if !strings.Contains(rawSecret, strings.Repeat("•", len("super-secret"))) {
		t.Fatalf("SecretPrompt missing masked prefilled value:\n%s", rawSecret)
	}
}
