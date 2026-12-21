package session

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/sdk-go/pkg/ai"
)

func searchStore(t *testing.T) *Store {
	t.Helper()
	store, err := openStoreIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// searchSession creates a closed session so the search reads only committed data.
func searchSession(t *testing.T, store *Store, opts CreateOptions, events ...Event) {
	t.Helper()
	opened, err := store.Create(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) > 0 {
		if err := opened.Append(context.Background(), events...); err != nil {
			t.Fatal(err)
		}
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
}

func searchMessage(id string, role ai.Role, content ai.Content) Event {
	return Event{Payload: MessageAppendPayload{Messages: []ai.Message{{ID: id, Role: role, Content: content}}}}
}

func searchIDs(t *testing.T, store *Store, query string, opts SearchOptions) []string {
	t.Helper()
	results, err := store.SearchSessions(context.Background(), query, opts)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(results))
	for i, result := range results {
		ids[i] = result.SessionID
	}
	return ids
}

func TestSearchSessionsMatchesMessagesToolsResultsAndPaths(t *testing.T) {
	store := searchStore(t)
	provider, model := "test", "test"
	opened, err := store.Create(context.Background(), CreateOptions{ID: "content"})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := opened.Snapshot()
	instructions, toolset := snapshot.CatalogueDigests()
	err = opened.Append(context.Background(),
		searchMessage("u1", ai.RoleUser, ai.TextContent("Deploy the auth service")),
		Event{Payload: InferenceStartPayload{
			Purpose: PurposeTurn, TurnID: "turn",
			Request:            EventConfig{Provider: &provider, Model: &model},
			Input:              InferenceInput{Conversation: &ConversationInput{}},
			InstructionsDigest: instructions, ToolsetDigest: toolset,
		}},
		Event{Source: &EventRef{Seq: 3}, Payload: MessageAppendPayload{Messages: []ai.Message{{
			ID: "a1", Role: ai.RoleAssistant,
			Content: ai.Content{ai.ToolCallBlock(ai.ToolCall{ID: "c1", Name: "Read", Input: `{"path":"internal/auth/token.go"}`})},
		}}}},
		searchMessage("u2", ai.RoleUser, ai.Content{
			ai.ToolResultBlock(ai.ToolResult{ToolCallID: "c1", ToolName: "Read", Content: ai.TextContent("refresh token failed")}),
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
	searchSession(t, store, CreateOptions{ID: "other"},
		searchMessage("u3", ai.RoleUser, ai.TextContent("Unrelated notes")),
	)
	for name, query := range map[string]string{
		"message text": "deploy",
		"tool name":    "read",
		"tool input":   "token.go",
		"tool result":  "refresh",
		"file path":    "internal/auth",
	} {
		t.Run(name, func(t *testing.T) {
			if got := searchIDs(t, store, query, SearchOptions{}); len(got) != 1 || got[0] != "content" {
				t.Fatalf("query %q = %v, want [content]", query, got)
			}
		})
	}
	if got := searchIDs(t, store, "no-such-token", SearchOptions{}); len(got) != 0 {
		t.Fatalf("unmatched query = %v", got)
	}
}

func TestSearchSessionsANDsTokensAndIgnoresCase(t *testing.T) {
	store := searchStore(t)
	searchSession(t, store, CreateOptions{ID: "both"},
		searchMessage("u1", ai.RoleUser, ai.TextContent("Alpha beta deployment")))
	searchSession(t, store, CreateOptions{ID: "alpha"},
		searchMessage("u2", ai.RoleUser, ai.TextContent("Alpha only")))
	for name, c := range map[string]struct {
		query string
		want  []string
	}{
		"single token": {"alpha", []string{"both", "alpha"}},
		"anded":        {"ALPHA BETA", []string{"both"}},
		"reordered":    {"beta  alpha", []string{"both"}},
		"mixed case":   {"aLpHa", []string{"both", "alpha"}},
		"missing one":  {"alpha gamma", nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := searchIDs(t, store, c.query, SearchOptions{})
			if len(got) != len(c.want) {
				t.Fatalf("query %q = %v, want %v", c.query, got, c.want)
			}
			seen := map[string]bool{}
			for _, id := range got {
				seen[id] = true
			}
			for _, id := range c.want {
				if !seen[id] {
					t.Fatalf("query %q = %v, want %v", c.query, got, c.want)
				}
			}
		})
	}
}

func TestSearchSessionsSkipsCorruptSessions(t *testing.T) {
	store := searchStore(t)
	searchSession(t, store, CreateOptions{ID: "good"},
		searchMessage("u1", ai.RoleUser, ai.TextContent("survivor needle")))
	searchSession(t, store, CreateOptions{ID: "broken"},
		searchMessage("u2", ai.RoleUser, ai.TextContent("needle")))
	if err := os.WriteFile(store.eventsPath("broken"), []byte("not a batch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := store.SearchSessions(context.Background(), "needle", SearchOptions{})
	if err != nil {
		t.Fatalf("one corrupt session failed the search: %v", err)
	}
	if len(results) != 1 || results[0].SessionID != "good" {
		t.Fatalf("results = %+v, want only good", results)
	}
}

func TestSearchSessionsHonorsCancellation(t *testing.T) {
	store := searchStore(t)
	searchSession(t, store, CreateOptions{ID: "one"},
		searchMessage("u1", ai.RoleUser, ai.TextContent("needle")))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.SearchSessions(ctx, "needle", SearchOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search error = %v", err)
	}
}

func TestSearchSessionsCachesByMtimeAndSize(t *testing.T) {
	store := searchStore(t)
	searchSession(t, store, CreateOptions{ID: "cached"},
		searchMessage("u1", ai.RoleUser, ai.TextContent("persistent needle")))
	path := store.eventsPath("cached")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, store, "needle", SearchOptions{}); len(got) != 1 {
		t.Fatalf("first search = %v", got)
	}
	// Same size and mtime: the cache must answer without reading the file,
	// even though the bytes are now unreadable garbage.
	garbage := bytes.Repeat([]byte("x"), len(data))
	if err := os.WriteFile(path, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, store, "needle", SearchOptions{}); len(got) != 1 || got[0] != "cached" {
		t.Fatalf("cached search rescanned: %v", got)
	}
	// A newer mtime invalidates the entry; the corrupt file is skipped.
	if err := os.Chtimes(path, info.ModTime().Add(2*time.Second), info.ModTime().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, store, "needle", SearchOptions{}); len(got) != 0 {
		t.Fatalf("changed file served stale entry: %v", got)
	}
}

func TestSearchSessionsSnippetIsTrimmedAroundMatch(t *testing.T) {
	store := searchStore(t)
	long := strings.Repeat("filler words before ", 20) + "needle in the middle " + strings.Repeat("filler words after ", 20)
	searchSession(t, store, CreateOptions{ID: "long"},
		searchMessage("u1", ai.RoleUser, ai.TextContent(long)))
	results, err := store.SearchSessions(context.Background(), "needle", SearchOptions{})
	if err != nil || len(results) != 1 || len(results[0].Snippets) != 1 {
		t.Fatalf("results = %+v err = %v", results, err)
	}
	snippet := results[0].Snippets[0]
	if !strings.Contains(snippet, "needle") || strings.Count(snippet, "\n") != 0 || len([]rune(snippet)) > snippetColumns {
		t.Fatalf("snippet = %q (%d runes)", snippet, len([]rune(snippet)))
	}
	if !strings.HasPrefix(snippet, "…") || !strings.HasSuffix(snippet, "…") {
		t.Fatalf("snippet lacks edge markers: %q", snippet)
	}
}

func TestSearchSessionsOrdersByScoreThenRecency(t *testing.T) {
	store := searchStore(t)
	searchSession(t, store, CreateOptions{ID: "low", CreatedAt: time.UnixMilli(100)},
		Event{Time: 1000, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u1", ai.RoleUser, "needle")}}})
	searchSession(t, store, CreateOptions{ID: "high", CreatedAt: time.UnixMilli(100)},
		Event{Time: 500, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u2", ai.RoleUser, "needle needle needle")}}})
	if got := searchIDs(t, store, "needle", SearchOptions{}); len(got) != 2 || got[0] != "high" {
		t.Fatalf("score order = %v, want high first", got)
	}
	searchSession(t, store, CreateOptions{ID: "newer", CreatedAt: time.UnixMilli(100)},
		Event{Time: 3000, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u3", ai.RoleUser, "unique needle")}}})
	searchSession(t, store, CreateOptions{ID: "older", CreatedAt: time.UnixMilli(100)},
		Event{Time: 2000, Payload: MessageAppendPayload{Messages: []ai.Message{eventText("u4", ai.RoleUser, "unique needle")}}})
	results, err := store.SearchSessions(context.Background(), "unique needle", SearchOptions{})
	if err != nil || len(results) != 2 {
		t.Fatalf("results = %+v err = %v", results, err)
	}
	if results[0].SessionID != "newer" || results[0].UpdatedAt.UnixMilli() != 3000 {
		t.Fatalf("recency order = %+v, want newer first", results)
	}
}

func TestSearchSessionsTitleAndLimit(t *testing.T) {
	store := searchStore(t)
	for _, id := range []string{"a", "b", "c"} {
		searchSession(t, store, CreateOptions{ID: id},
			Event{Payload: SessionUpdatePayload{State: &StatePatch{Title: SetField("Generated " + id)}}},
			searchMessage("u-"+id, ai.RoleUser, ai.TextContent("shared needle")))
	}
	if _, err := updateAttrs(store.sessionDir("a"), AttrsPatch{Title: SetField("Mine")}); err != nil {
		t.Fatal(err)
	}
	results, err := store.SearchSessions(context.Background(), "needle", SearchOptions{Limit: 2})
	if err != nil || len(results) != 2 {
		t.Fatalf("limit results = %+v err = %v", results, err)
	}
	all, err := store.SearchSessions(context.Background(), "shared", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, result := range all {
		titles[result.SessionID] = result.Title
		if result.Path != store.sessionDir(result.SessionID) {
			t.Fatalf("path = %q", result.Path)
		}
	}
	if titles["a"] != "Mine" || titles["b"] != "Generated b" {
		t.Fatalf("titles = %v", titles)
	}
}

func TestSearchSessionsMemoryStore(t *testing.T) {
	store := OpenMemoryStore("project", "/workspace", "/workspace")
	opened, err := store.Create(context.Background(), CreateOptions{ID: "mem"})
	if err != nil {
		t.Fatal(err)
	}
	if err := opened.Append(context.Background(), searchMessage("u1", ai.RoleUser, ai.TextContent("memory needle"))); err != nil {
		t.Fatal(err)
	}
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, store, "MEMORY", SearchOptions{}); len(got) != 1 || got[0] != "mem" {
		t.Fatalf("memory search = %v", got)
	}
}
