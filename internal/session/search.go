package session

// Content search over persisted session records: /resume uses it to find a
// conversation by what was said in it, not only by its title.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/genai-io/sdk-go/pkg/ai"
	sdksession "github.com/genai-io/sdk-go/pkg/session"
)

const (
	defaultSearchLimit = 20
	maxSearchSnippets  = 3
	snippetColumns     = 120

	// The in-memory index holds extracted searchable text, never whole
	// sessions. Caps keep a long-lived TUI process bounded.
	maxSearchDocBytes     = 256 << 10 // one message, tool result or path list
	maxSearchSessionBytes = 4 << 20   // extracted text kept for one session
	searchCacheEntries    = 64
	searchCacheBytes      = 32 << 20
)

// SearchOptions tunes content search.
type SearchOptions struct {
	Limit int // maximum results; zero means 20
}

// SearchResult is one session that matched every query token.
type SearchResult struct {
	SessionID string
	Title     string // user-chosen title, else the generated one
	Path      string // session directory
	UpdatedAt time.Time
	Score     int
	Snippets  []string // short surrounding excerpts, one per matched token at most
}

// SearchSessions scans this project's live session records for query tokens,
// case-insensitively, across message text, tool names and inputs, tool results
// and file paths mentioned there. Tokens are whitespace-separated and ANDed.
// Unreadable or corrupt sessions are skipped. Extracted text is cached by the
// events file's size and modification time so re-typing does not rescan
// unchanged sessions.
func (s *Store) SearchSessions(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	if err := s.check(ctx); err != nil {
		return nil, err
	}
	tokens := searchTokens(query)
	if len(tokens) == 0 {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	var results []SearchResult
	var err error
	if s.isMemory() {
		results = s.searchMemory(tokens)
	} else {
		results, err = s.searchDisk(ctx, tokens)
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if !results[i].UpdatedAt.Equal(results[j].UpdatedAt) {
			return results[i].UpdatedAt.After(results[j].UpdatedAt)
		}
		return results[i].SessionID > results[j].SessionID
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

func searchTokens(query string) []string {
	var tokens []string
	for _, token := range strings.Fields(strings.ToLower(query)) {
		if token != "" {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

func (s *Store) searchDisk(ctx context.Context, tokens []string) ([]SearchResult, error) {
	root := s.sessionsRoot()
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cache := s.searchIndex()
	var results []SearchResult
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		id := e.Name()
		if ValidateStorageID(id) != nil {
			continue
		}
		dir := filepath.Join(root, id)
		path := filepath.Join(dir, eventsFileName)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		cached, ok := cache.get(id, info.Size(), info.ModTime())
		if !ok {
			cached, err = s.scanSearchSession(ctx, dir)
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				continue // unreadable or corrupt: one bad session never hides the rest
			}
			if after, aerr := os.Stat(path); aerr == nil && after.Size() == info.Size() && after.ModTime().Equal(info.ModTime()) {
				cache.put(id, info.Size(), info.ModTime(), cached)
			}
		}
		attrs, _ := readAttrs(dir)
		if result, ok := cached.match(tokens); ok {
			result.SessionID = id
			result.Path = dir
			result.Title = attrs.Title
			if result.Title == "" {
				result.Title = cached.title
			}
			results = append(results, result)
		}
	}
	return results, nil
}

func (s *Store) searchMemory(tokens []string) []SearchResult {
	type memoryTarget struct {
		events []Event
		title  string
	}
	s.memory.mu.Lock()
	targets := make(map[string]memoryTarget, len(s.memory.sessions))
	for id, rec := range s.memory.sessions {
		targets[id] = memoryTarget{events: rec.projection.data.Events, title: rec.attrs.Title}
	}
	s.memory.mu.Unlock()
	var results []SearchResult
	for id, target := range targets {
		entry := searchEntryOf(target.events)
		if result, ok := entry.match(tokens); ok {
			result.SessionID = id
			result.Title = target.title
			if result.Title == "" {
				result.Title = entry.title
			}
			results = append(results, result)
		}
	}
	return results
}

// searchEntry is the extracted, matchable text of one session.
type searchEntry struct {
	docs    []string
	title   string
	updated int64 // Unix ms of the last appended message, else creation
	bytes   int
}

func (e *searchEntry) match(tokens []string) (SearchResult, bool) {
	counts := make([]int, len(tokens))
	snippets := make([]string, len(tokens))
	for _, doc := range e.docs {
		lower := strings.ToLower(doc)
		for i, token := range tokens {
			n := strings.Count(lower, token)
			if n == 0 {
				continue
			}
			counts[i] += n
			if snippets[i] == "" {
				snippets[i] = snippetAround(doc, token, snippetColumns)
			}
		}
	}
	score := 0
	var out []string
	for i := range tokens {
		if counts[i] == 0 {
			return SearchResult{}, false
		}
		score += min(counts[i], 10)
	}
	if len(tokens) > 1 {
		phrase := strings.Join(tokens, " ")
		for _, doc := range e.docs {
			if strings.Contains(strings.ToLower(doc), phrase) {
				score += 5
				break
			}
		}
	}
	for _, snippet := range snippets {
		if snippet != "" && len(out) < maxSearchSnippets {
			out = append(out, snippet)
		}
	}
	return SearchResult{UpdatedAt: time.UnixMilli(e.updated), Score: score, Snippets: out}, true
}

// scanSearchSession streams one session's committed batches, keeping only
// extracted text. A malformed batch fails the session; the caller skips it.
func (s *Store) scanSearchSession(ctx context.Context, dir string) (*searchEntry, error) {
	entry := &searchEntry{}
	budget := maxSearchSessionBytes
	for committed, err := range s.readEventBatches(ctx, dir) {
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := committed.Batch
		if len(b.Records) != 1 || b.Records[0].Type != sdksession.TypeApp || b.Records[0].Name != "san.events" {
			return nil, errNotEvents
		}
		payload, err := decodeEventBatchPayload(b.Records[0].Data)
		if err != nil {
			return nil, err
		}
		for _, event := range payload.Events {
			entry.addEvent(event, &budget)
		}
	}
	return entry, nil
}

func searchEntryOf(events []Event) *searchEntry {
	entry := &searchEntry{}
	budget := maxSearchSessionBytes
	for _, event := range events {
		entry.addEvent(event, &budget)
	}
	return entry
}

func (e *searchEntry) addEvent(event Event, budget *int) {
	if event.Seq == 1 {
		e.updated = max(e.updated, event.Time) // creation counts when nothing was said
	}
	switch p := event.Payload.(type) {
	case *SessionUpdatePayload:
		if p.State != nil {
			patchTo(&e.title, p.State.Title)
		}
	case *MessageAppendPayload:
		e.updated = max(e.updated, event.Time)
		for _, message := range p.Messages {
			for _, block := range message.Content {
				switch block.Type {
				case ai.BlockText:
					e.add(block.Text, budget)
				case ai.BlockToolCall:
					if block.ToolCall != nil {
						e.add(block.ToolCall.Name, budget)
						e.add(block.ToolCall.Input, budget)
					}
				case ai.BlockToolResult:
					if block.ToolResult != nil {
						e.add(block.ToolResult.ToolName, budget)
						e.add(block.ToolResult.Text(), budget)
					}
				}
			}
		}
	case *ToolFinishPayload:
		if p.Error != nil {
			e.add(p.Error.Message, budget)
		}
		e.add(p.Reason, budget)
		e.add(string(p.Details), budget)
	case *BranchSummarizePayload:
		e.add(p.Summary.Text(), budget)
		e.addCompactDetails(p.Details, budget)
	case *ContextCompactPayload:
		e.add(p.Summary.Text(), budget)
		e.addCompactDetails(p.Details, budget)
	}
}

func (e *searchEntry) addCompactDetails(details *CompactDetails, budget *int) {
	if details == nil {
		return
	}
	for _, path := range details.ReadFiles {
		e.add(path, budget)
	}
	for _, path := range details.ModifiedFiles {
		e.add(path, budget)
	}
}

// add keeps one searchable document, truncating at the per-document and
// per-session byte budgets so a huge tool result cannot pin a whole session.
func (e *searchEntry) add(text string, budget *int) {
	text = strings.TrimSpace(text)
	if text == "" || *budget <= 0 {
		return
	}
	if len(text) > maxSearchDocBytes {
		text = truncateUTF8(text, maxSearchDocBytes)
	}
	if len(text) > *budget {
		text = truncateUTF8(text, *budget)
	}
	if text == "" {
		return
	}
	e.docs = append(e.docs, text)
	e.bytes += len(text)
	*budget -= len(text)
}

func truncateUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := text[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// snippetAround returns a whitespace-collapsed excerpt of about limit runes
// around the first case-insensitive occurrence of token.
func snippetAround(text, token string, limit int) string {
	index := foldIndex(text, token)
	if index < 0 {
		return ""
	}
	start := max(0, index-limit/3)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(len(text), index+len(token)+limit)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	fragment := strings.Join(strings.Fields(text[start:end]), " ")
	runes := []rune(fragment)
	keep := limit
	if start > 0 {
		keep-- // room for the leading ellipsis
	}
	if end < len(text) {
		keep-- // room for the trailing ellipsis
	}
	if len(runes) > keep {
		runes = runes[:max(keep, 0)]
	}
	out := string(runes)
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}

// foldIndex is a case-insensitive strings.Index that keeps byte offsets into
// the original text, so snippets preserve the author's casing.
func foldIndex(text, sub string) int {
	for i := 0; i < len(text); {
		if hasFoldPrefix(text[i:], sub) {
			return i
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		i += size
	}
	return -1
}

func hasFoldPrefix(text, prefix string) bool {
	for _, want := range prefix {
		got, size := utf8.DecodeRuneInString(text)
		if size == 0 || !equalFoldRune(got, want) {
			return false
		}
		text = text[size:]
	}
	return true
}

func equalFoldRune(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// searchCache remembers extracted session text keyed by the events file's
// size and modification time. A changed file is rescanned; unchanged files
// are reused while the user edits the query.
type searchCache struct {
	mu      sync.Mutex
	entries map[string]*searchCacheEntry
	bytes   int
	tick    uint64
}

type searchCacheEntry struct {
	searchEntry
	size int64
	mod  time.Time
	used uint64
}

func newSearchCache() *searchCache {
	return &searchCache{entries: map[string]*searchCacheEntry{}}
}

// searchIndex lazily creates this store's cache; a zero Store stays usable.
func (s *Store) searchIndex() *searchCache {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if s.searchCache == nil {
		s.searchCache = newSearchCache()
	}
	return s.searchCache
}

func (c *searchCache) get(id string, size int64, mod time.Time) (*searchEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok || e.size != size || !e.mod.Equal(mod) {
		return nil, false
	}
	c.tick++
	e.used = c.tick
	return &e.searchEntry, true
}

func (c *searchCache) put(id string, size int64, mod time.Time, entry *searchEntry) {
	if entry.bytes > searchCacheBytes {
		return // too large to keep; it stays searchable, just uncached
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[id]; ok {
		c.bytes -= old.bytes
		delete(c.entries, id)
	}
	for len(c.entries) >= searchCacheEntries || c.bytes+entry.bytes > searchCacheBytes {
		oldestID := ""
		var oldest uint64
		for key, e := range c.entries {
			if oldestID == "" || e.used < oldest {
				oldestID, oldest = key, e.used
			}
		}
		if oldestID == "" {
			break
		}
		c.bytes -= c.entries[oldestID].bytes
		delete(c.entries, oldestID)
	}
	c.tick++
	c.entries[id] = &searchCacheEntry{searchEntry: *entry, size: size, mod: mod, used: c.tick}
	c.bytes += entry.bytes
}
