package importcompat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func claudeSessionConfigDir(opts Options) string {
	if dir := strings.TrimSpace(opts.env("CLAUDE_CONFIG_DIR")); dir != "" {
		return expandHome(dir, opts.HomeDir)
	}
	return filepath.Join(opts.HomeDir, ".claude")
}

func listClaudeSessionCandidates(p *planner) ([]sessionCandidate, error) {
	projectsDir := filepath.Join(claudeSessionConfigDir(p.opts), "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []sessionCandidate
	for _, project := range entries {
		if !project.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, project.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(strings.ToLower(file.Name()), ".jsonl") {
				continue
			}
			path := filepath.Join(dir, file.Name())
			id := strings.TrimSuffix(file.Name(), filepath.Ext(file.Name()))
			meta := readClaudeSessionMeta(path)
			capturedPath := path
			capturedID := id
			if meta.SessionID != "" {
				capturedID = meta.SessionID
			}
			info, _ := file.Info()
			size := int64(0)
			updated := time.Time{}
			if info != nil {
				size = info.Size()
				updated = info.ModTime()
			}
			if meta.UpdatedAt.After(updated) {
				updated = meta.UpdatedAt
			}
			out = append(out, sessionCandidate{
				Source:    SourceClaude,
				ID:        capturedID,
				Title:     meta.Title,
				Directory: meta.CWD,
				CreatedAt: meta.CreatedAt,
				UpdatedAt: updated,
				Size:      size,
				load: func() (*ImportedSession, error) {
					return loadClaudeSessionFile(p, capturedPath, capturedID)
				},
			})
		}
	}
	return out, nil
}

func loadClaudeSessionByID(p *planner, id string) (*ImportedSession, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	projectsDir := filepath.Join(claudeSessionConfigDir(p.opts), "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, project := range entries {
		if !project.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, project.Name())
		direct := filepath.Join(dir, id+".jsonl")
		if existingFile(direct) {
			return loadClaudeSessionFile(p, direct, id)
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(strings.ToLower(file.Name()), ".jsonl") {
				continue
			}
			path := filepath.Join(dir, file.Name())
			meta := readClaudeSessionMeta(path)
			if meta.SessionID == id {
				return loadClaudeSessionFile(p, path, id)
			}
		}
	}
	return nil, nil
}

type claudeSessionMeta struct {
	SessionID string
	CWD       string
	Title     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type claudeTranscriptLine struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId"`
	CWD         string          `json:"cwd"`
	Timestamp   string          `json:"timestamp"`
	UUID        string          `json:"uuid"`
	Summary     string          `json:"summary"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	Message     json.RawMessage `json:"message"`
}

type claudeTranscriptMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Model   string          `json:"model"`
}

type claudeContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func readClaudeSessionMeta(path string) claudeSessionMeta {
	var meta claudeSessionMeta
	f, err := os.Open(path)
	if err != nil {
		return meta
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64<<10)
	lines := 0
	for lines < 300 {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			lines++
			var obj claudeTranscriptLine
			if json.Unmarshal(bytes.TrimSpace(line), &obj) == nil {
				if meta.SessionID == "" && obj.SessionID != "" {
					meta.SessionID = obj.SessionID
				}
				if meta.CWD == "" && obj.CWD != "" {
					meta.CWD = obj.CWD
				}
				if ts := parseTranscriptTime(obj.Timestamp); !ts.IsZero() {
					if meta.CreatedAt.IsZero() || ts.Before(meta.CreatedAt) {
						meta.CreatedAt = ts
					}
					if ts.After(meta.UpdatedAt) {
						meta.UpdatedAt = ts
					}
				}
				if meta.Title == "" && obj.Type == "summary" && strings.TrimSpace(obj.Summary) != "" {
					meta.Title = strings.TrimSpace(obj.Summary)
				}
				if meta.Title == "" && (obj.Type == "user" || obj.Type == "assistant") && !obj.IsSidechain && !obj.IsMeta {
					role, text := extractClaudeMessage(obj.Message)
					if obj.Type == "user" && role == "user" && text != "" {
						meta.Title = truncateSessionTitle(text, 72)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return meta
}

func loadClaudeSessionFile(p *planner, path, fallbackID string) (*ImportedSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sess := &ImportedSession{
		Source:   SourceClaude,
		SourceID: fallbackID,
	}
	info, _ := f.Stat()
	if info != nil {
		sess.UpdatedAt = info.ModTime()
	}
	reader := bufio.NewReaderSize(f, 256<<10)
	var titleFromSummary string
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var obj claudeTranscriptLine
			if err := json.Unmarshal(bytes.TrimSpace(line), &obj); err != nil {
				p.warn("skipped malformed Claude transcript line in %s: %v", path, err)
			} else {
				if sess.SourceID == "" && obj.SessionID != "" {
					sess.SourceID = obj.SessionID
				}
				if sess.Directory == "" && obj.CWD != "" {
					sess.Directory = obj.CWD
				}
				ts := parseTranscriptTime(obj.Timestamp)
				if !ts.IsZero() {
					if sess.CreatedAt.IsZero() || ts.Before(sess.CreatedAt) {
						sess.CreatedAt = ts
					}
					if ts.After(sess.UpdatedAt) {
						sess.UpdatedAt = ts
					}
				}
				if obj.Type == "summary" {
					if s := strings.TrimSpace(obj.Summary); s != "" && titleFromSummary == "" {
						titleFromSummary = truncateSessionTitle(s, 72)
					}
				}
				if (obj.Type == "user" || obj.Type == "assistant") && !obj.IsSidechain && !obj.IsMeta {
					role, text := extractClaudeMessage(obj.Message)
					if text != "" {
						if role == "" {
							role = obj.Type
						}
						item := SessionItem{
							Kind:     sessionItemMessage,
							Role:     role,
							Text:     text,
							SourceID: obj.UUID,
							Time:     ts,
						}
						if role == "assistant" {
							item.Model = claudeMessageModel(obj.Message)
						}
						sess.Items = append(sess.Items, item)
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, readErr
		}
	}
	if len(sess.Items) == 0 {
		return sess, nil
	}
	if titleFromSummary != "" {
		sess.Title = titleFromSummary
	} else {
		sess.Title = deriveSessionTitle(sess)
	}
	return sess, nil
}

func extractClaudeMessage(raw json.RawMessage) (role, text string) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", ""
	}
	// Some transcript writers store the message as a plain string.
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return "user", strings.TrimSpace(plain)
	}
	var msg claudeTranscriptMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return "", ""
	}
	role = strings.ToLower(strings.TrimSpace(msg.Role))
	content := bytes.TrimSpace(msg.Content)
	if len(content) == 0 {
		return role, ""
	}
	var contentString string
	if json.Unmarshal(content, &contentString) == nil {
		return role, strings.TrimSpace(contentString)
	}
	var blocks []claudeContentBlock
	if err := json.Unmarshal(content, &blocks); err != nil {
		return role, ""
	}
	var parts []string
	for _, block := range blocks {
		if strings.EqualFold(block.Type, "text") {
			if t := strings.TrimSpace(block.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return role, strings.TrimSpace(strings.Join(parts, "\n\n"))
}

func claudeMessageModel(raw json.RawMessage) string {
	var msg claudeTranscriptMessage
	if json.Unmarshal(raw, &msg) != nil {
		return ""
	}
	return strings.TrimSpace(msg.Model)
}

func parseTranscriptTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}
