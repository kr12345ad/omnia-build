package importcompat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func codexSessionHome(opts Options) string {
	if home := strings.TrimSpace(opts.env("CODEX_HOME")); home != "" {
		return expandHome(home, opts.HomeDir)
	}
	return filepath.Join(opts.HomeDir, ".codex")
}

func listCodexSessionCandidates(p *planner) ([]sessionCandidate, error) {
	home := codexSessionHome(p.opts)
	var roots []string
	for _, name := range []string{"sessions", "archived_sessions"} {
		dir := filepath.Join(home, name)
		if existingDir(dir) {
			roots = append(roots, dir)
		}
	}
	if len(roots) == 0 {
		return nil, nil
	}
	var out []sessionCandidate
	seenPath := map[string]bool{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(strings.ToLower(name), ".jsonl") {
				return nil
			}
			if seenPath[path] {
				return nil
			}
			seenPath[path] = true
			meta := readCodexSessionMeta(path)
			id := meta.ID
			if id == "" {
				id = strings.TrimSuffix(name, filepath.Ext(name))
			}
			info, _ := entry.Info()
			var updated time.Time
			var size int64
			if info != nil {
				updated = info.ModTime()
				size = info.Size()
			}
			capturedPath := path
			capturedID := id
			out = append(out, sessionCandidate{
				Source:    SourceCodex,
				ID:        capturedID,
				SessionID: meta.SessionID,
				ParentID:  meta.ParentThreadID,
				Directory: meta.CWD,
				CreatedAt: meta.CreatedAt,
				UpdatedAt: updated,
				Size:      size,
				load: func() (*ImportedSession, error) {
					return loadCodexSessionFile(p, capturedPath, capturedID)
				},
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func loadCodexSessionByID(p *planner, id string) (*ImportedSession, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	candidates, err := listCodexSessionCandidates(p)
	if err != nil {
		return nil, err
	}
	type match struct {
		candidate sessionCandidate
		exact     bool
	}
	var matches []match
	for _, c := range candidates {
		if c.ID == id {
			matches = append(matches, match{candidate: c, exact: true})
			continue
		}
		if c.SessionID == id || c.ParentID == id {
			matches = append(matches, match{candidate: c, exact: false})
		}
	}
	if len(matches) == 0 {
		return nil, nil
	}
	// Prefer the rollout whose own thread ID matches; for a parent/root ID
	// match, pick the largest rollout so the main transcript wins over small
	// resumed/continuation rollouts.
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].exact != matches[j].exact {
			return matches[i].exact
		}
		return matches[i].candidate.Size > matches[j].candidate.Size
	})
	return matches[0].candidate.load()
}

type codexSessionMetaInfo struct {
	ID             string
	SessionID      string
	ParentThreadID string
	CWD            string
	CreatedAt      time.Time
}

type codexMetaLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Payload   struct {
		ID             string `json:"id"`
		SessionID      string `json:"session_id"`
		ParentThreadID string `json:"parent_thread_id"`
		CWD            string `json:"cwd"`
		Timestamp      string `json:"timestamp"`
	} `json:"payload"`
}

func readCodexSessionMeta(path string) codexSessionMetaInfo {
	f, err := os.Open(path)
	if err != nil {
		return codexSessionMetaInfo{}
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64<<10)
	line, readErr := reader.ReadBytes('\n')
	if len(line) == 0 && readErr != nil {
		return codexSessionMetaInfo{}
	}
	var obj codexMetaLine
	if json.Unmarshal(bytes.TrimSpace(line), &obj) != nil {
		return codexSessionMetaInfo{}
	}
	meta := codexSessionMetaInfo{
		ID:             strings.TrimSpace(obj.Payload.ID),
		SessionID:      strings.TrimSpace(obj.Payload.SessionID),
		ParentThreadID: strings.TrimSpace(obj.Payload.ParentThreadID),
		CWD:            strings.TrimSpace(obj.Payload.CWD),
	}
	ts := parseTranscriptTime(obj.Payload.Timestamp)
	if ts.IsZero() {
		ts = parseTranscriptTime(obj.Timestamp)
	}
	meta.CreatedAt = ts
	return meta
}

type codexTranscriptLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexTranscriptPayload struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	ID      string `json:"id"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func loadCodexSessionFile(p *planner, path, fallbackID string) (*ImportedSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sess := &ImportedSession{
		Source:   SourceCodex,
		SourceID: fallbackID,
	}
	if info, statErr := f.Stat(); statErr == nil {
		sess.UpdatedAt = info.ModTime()
	}
	reader := bufio.NewReaderSize(f, 256<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var obj codexTranscriptLine
			if err := json.Unmarshal(bytes.TrimSpace(line), &obj); err != nil {
				p.warn("skipped malformed Codex transcript line in %s: %v", path, err)
			} else {
				ts := parseTranscriptTime(obj.Timestamp)
				if !ts.IsZero() && ts.After(sess.UpdatedAt) {
					sess.UpdatedAt = ts
				}
				if obj.Type == "session_meta" {
					var payload struct {
						ID        string `json:"id"`
						CWD       string `json:"cwd"`
						Timestamp string `json:"timestamp"`
					}
					if json.Unmarshal(obj.Payload, &payload) == nil {
						if payload.ID != "" {
							sess.SourceID = payload.ID
						}
						if payload.CWD != "" {
							sess.Directory = payload.CWD
						}
						if t := parseTranscriptTime(payload.Timestamp); !t.IsZero() {
							sess.CreatedAt = t
						}
					}
					if sess.CreatedAt.IsZero() && !ts.IsZero() {
						sess.CreatedAt = ts
					}
				}
				if obj.Type == "response_item" {
					var payload codexTranscriptPayload
					if json.Unmarshal(obj.Payload, &payload) == nil && payload.Type == "message" {
						role := strings.ToLower(strings.TrimSpace(payload.Role))
						if role == "user" || role == "assistant" {
							var parts []string
							for _, block := range payload.Content {
								typ := strings.ToLower(strings.TrimSpace(block.Type))
								if role == "user" && (typ == "input_text" || typ == "text") {
									if t := strings.TrimSpace(block.Text); t != "" {
										parts = append(parts, t)
									}
								}
								if role == "assistant" && (typ == "output_text" || typ == "text") {
									if t := strings.TrimSpace(block.Text); t != "" {
										parts = append(parts, t)
									}
								}
							}
							text := strings.TrimSpace(strings.Join(parts, "\n\n"))
							if role == "user" && isCodexContextMessage(text) {
								text = ""
							}
							if text != "" {
								sess.Items = append(sess.Items, SessionItem{
									Kind:     sessionItemMessage,
									Role:     role,
									Text:     text,
									SourceID: payload.ID,
									Time:     ts,
								})
							}
						}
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
	if sess.CreatedAt.IsZero() && !sess.Items[0].Time.IsZero() {
		sess.CreatedAt = sess.Items[0].Time
	}
	if sess.Title == "" {
		sess.Title = deriveSessionTitle(sess)
	}
	return sess, nil
}

func isCodexContextMessage(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	for _, prefix := range []string{
		"<environment_context>",
		"<permissions instructions>",
		"<skills_instructions>",
		"<recommended_plugins>",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}
