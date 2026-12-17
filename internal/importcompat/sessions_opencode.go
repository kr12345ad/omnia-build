package importcompat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func openCodeDBPath(opts Options) string {
	dataDir := strings.TrimSpace(opts.env("OPENCODE_DATA_DIR"))
	if dataDir != "" {
		return filepath.Join(expandHome(dataDir, opts.HomeDir), "opencode.db")
	}
	if xdg := strings.TrimSpace(opts.env("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(expandHome(xdg, opts.HomeDir), "opencode", "opencode.db")
	}
	return filepath.Join(opts.HomeDir, ".local", "share", "opencode", "opencode.db")
}

func sqliteReadOnlyDSN(path string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	return u.String() + "?mode=ro&_pragma=busy_timeout(5000)"
}

func openOpenCodeDB(opts Options) (*sql.DB, bool, error) {
	path := openCodeDBPath(opts)
	if !existingFile(path) {
		return nil, false, nil
	}
	db, err := sql.Open("sqlite", sqliteReadOnlyDSN(path))
	if err != nil {
		return nil, true, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, true, fmt.Errorf("open %s: %w", path, err)
	}
	return db, true, nil
}

func listOpenCodeSessionCandidates(p *planner) ([]sessionCandidate, error) {
	db, exists, err := openOpenCodeDB(p.opts)
	if !exists || err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT id, COALESCE(title, ''), directory, time_created, time_updated FROM session_v2 ORDER BY time_updated DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []sessionCandidate
	for rows.Next() {
		var id, title, directory string
		var createdMS, updatedMS int64
		if err := rows.Scan(&id, &title, &directory, &createdMS, &updatedMS); err != nil {
			return nil, err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		capturedID := id
		out = append(out, sessionCandidate{
			Source:    SourceOpenCode,
			ID:        id,
			Title:     title,
			Directory: directory,
			CreatedAt: msTime(createdMS),
			UpdatedAt: msTime(updatedMS),
			load: func() (*ImportedSession, error) {
				return loadOpenCodeSessionByID(p, capturedID)
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func loadOpenCodeSessionByID(p *planner, id string) (*ImportedSession, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	db, exists, err := openOpenCodeDB(p.opts)
	if !exists || err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var title, directory string
	var createdMS, updatedMS int64
	err = db.QueryRow(`SELECT COALESCE(title, ''), directory, time_created, time_updated FROM session_v2 WHERE id = ?`, id).
		Scan(&title, &directory, &createdMS, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	textParts := loadOpenCodeTextParts(db, id)
	rows, err := db.Query(`SELECT id, seq, type, time_created, data FROM session_message WHERE session_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	sess := &ImportedSession{
		Source:    SourceOpenCode,
		SourceID:  id,
		Title:     strings.TrimSpace(title),
		Directory: directory,
		CreatedAt: msTime(createdMS),
		UpdatedAt: msTime(updatedMS),
	}
	for rows.Next() {
		var messageID string
		var seq, timeCreated int64
		var typ, data string
		if err := rows.Scan(&messageID, &seq, &typ, &timeCreated, &data); err != nil {
			return nil, err
		}
		item, ok, err := parseOpenCodeMessage(typ, data, timeCreated, textParts[messageID])
		if err != nil {
			p.warn("skipped OpenCode session %q message seq %d: %v", id, seq, err)
			continue
		}
		if ok {
			sess.Items = append(sess.Items, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(sess.Items) == 0 {
		return sess, nil
	}
	if sess.Title == "" {
		sess.Title = deriveSessionTitle(sess)
	}
	return sess, nil
}

type openCodeMessageData struct {
	Time struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Text    string `json:"text"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
	Model   *struct {
		ID         string `json:"id"`
		ProviderID string `json:"providerID"`
	} `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// loadOpenCodeTextParts reads assistant/user text stored in the newer
// session_part table (OpenCode moved message content out of session_message).
// Older databases without session_part simply yield an empty map.
func loadOpenCodeTextParts(db *sql.DB, sessionID string) map[string][]string {
	var exists int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'session_part'`).Scan(&exists); err != nil || exists == 0 {
		return nil
	}
	rows, err := db.Query(`SELECT message_id, data FROM session_part WHERE session_id = ? AND type = 'text' ORDER BY message_id, ordinal`, sessionID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	parts := map[string][]string{}
	for rows.Next() {
		var messageID, data string
		if err := rows.Scan(&messageID, &data); err != nil {
			continue
		}
		var part struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(data), &part) != nil {
			continue
		}
		if text := strings.TrimSpace(part.Text); text != "" {
			parts[messageID] = append(parts[messageID], text)
		}
	}
	return parts
}

func parseOpenCodeMessage(typ, data string, timeCreatedMS int64, textParts []string) (SessionItem, bool, error) {
	typ = strings.ToLower(strings.TrimSpace(typ))
	switch typ {
	case "user", "assistant", "compaction":
	default:
		return SessionItem{}, false, nil
	}
	var parsed openCodeMessageData
	if err := json.Unmarshal([]byte(data), &parsed); err != nil {
		return SessionItem{}, false, err
	}
	ts := parsed.Time.Created
	if ts == 0 {
		ts = parsed.Time.Completed
	}
	if ts == 0 {
		ts = timeCreatedMS
	}
	t := msTime(ts)
	switch typ {
	case "user":
		text := strings.TrimSpace(parsed.Text)
		if text == "" {
			text = strings.TrimSpace(strings.Join(textParts, "\n\n"))
		}
		if text == "" {
			return SessionItem{}, false, nil
		}
		return SessionItem{Kind: sessionItemMessage, Role: "user", Text: text, Time: t}, true, nil
	case "assistant":
		var parts []string
		for _, block := range parsed.Content {
			if strings.EqualFold(block.Type, "text") {
				if text := strings.TrimSpace(block.Text); text != "" {
					parts = append(parts, text)
				}
			}
		}
		text := strings.TrimSpace(strings.Join(parts, "\n\n"))
		if text == "" {
			text = strings.TrimSpace(strings.Join(textParts, "\n\n"))
		}
		if text == "" && (parsed.Model == nil || parsed.Model.ID == "") {
			return SessionItem{}, false, nil
		}
		item := SessionItem{Kind: sessionItemMessage, Role: "assistant", Text: text, Time: t}
		if parsed.Model != nil {
			item.Model = strings.TrimSpace(parsed.Model.ID)
			item.Provider = strings.TrimSpace(parsed.Model.ProviderID)
		}
		if text == "" {
			return SessionItem{}, false, nil
		}
		return item, true, nil
	case "compaction":
		if !strings.EqualFold(strings.TrimSpace(parsed.Status), "completed") {
			return SessionItem{}, false, nil
		}
		summary := strings.TrimSpace(parsed.Summary)
		if summary == "" {
			return SessionItem{}, false, nil
		}
		return SessionItem{Kind: sessionItemCompaction, Text: summary, Time: t}, true, nil
	}
	return SessionItem{}, false, nil
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
