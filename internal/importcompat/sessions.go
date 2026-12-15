package importcompat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/sdk-go/pkg/ai"
)

// ImportedSession is one source conversation normalized into San messages and
// compaction boundaries.
type ImportedSession struct {
	Source    Source
	SourceID  string
	Title     string
	Directory string
	CreatedAt time.Time
	UpdatedAt time.Time
	Items     []SessionItem
}

// SessionItem kinds.
const (
	sessionItemMessage    = "message"
	sessionItemCompaction = "compaction"
)

// SessionItem is one ordered user/assistant message or completed context
// compaction from a source transcript.
type SessionItem struct {
	Kind     string
	Role     string // "user" or "assistant" for message items
	Text     string
	SourceID string
	Time     time.Time
	Model    string
	Provider string
}

// SessionImportResult reports what ApplySessions wrote to the San store.
type SessionImportResult struct {
	Imported int
	Skipped  int
	IDs      []string
}

// MessageCount returns the number of importable user and assistant messages.
func (s *ImportedSession) MessageCount() int {
	if s == nil {
		return 0
	}
	n := 0
	for _, item := range s.Items {
		if item.Kind == sessionItemMessage {
			n++
		}
	}
	return n
}

// ImportedSessionID returns the deterministic San storage ID for a source
// session so repeated imports do not duplicate history.
func ImportedSessionID(source Source, sourceID string) string {
	sum := sha256.Sum256([]byte(string(source) + "\x00" + sourceID))
	return "imp-" + string(source) + "-" + hex.EncodeToString(sum[:8])
}

// ApplySessions writes the planned conversations into San's project session
// store for workDir. Already-imported source sessions are skipped. The plan's
// session count is updated to reflect what was actually imported.
func (p *Plan) ApplySessions(ctx context.Context, workDir string) (SessionImportResult, error) {
	var result SessionImportResult
	if p == nil || len(p.Sessions) == 0 {
		return result, nil
	}
	store, err := session.OpenStore(ctx, workDir)
	if err != nil {
		return result, err
	}
	defer func() { _ = store.Close() }()

	for i := range p.Sessions {
		imported := &p.Sessions[i]
		if imported.SourceID == "" {
			p.warn("skipped %s session with empty id", imported.Source)
			result.Skipped++
			continue
		}
		if len(imported.Items) == 0 {
			continue
		}
		targetID := ImportedSessionID(imported.Source, imported.SourceID)
		if _, readErr := store.Read(ctx, targetID); readErr == nil {
			result.Skipped++
			p.warn("skipped %s session %q: already imported as %s", imported.Source, imported.SourceID, targetID)
			continue
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return result, fmt.Errorf("check imported session %s: %w", targetID, readErr)
		}
		if err := applyImportedSession(ctx, store, targetID, workDir, imported); err != nil {
			return result, fmt.Errorf("import %s session %q: %w", imported.Source, imported.SourceID, err)
		}
		result.Imported++
		result.IDs = append(result.IDs, targetID)
	}
	if p.Counts == nil {
		p.Counts = make(map[string]int)
	}
	p.Counts[kindSession] = result.Imported
	return result, nil
}

func applyImportedSession(ctx context.Context, store *session.Store, targetID, workDir string, imported *ImportedSession) (err error) {
	createdAt := imported.CreatedAt
	if createdAt.IsZero() {
		createdAt = imported.UpdatedAt
	}
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	createOpts := session.CreateOptions{
		ID:         targetID,
		InitialCWD: workDir,
		CreatedAt:  createdAt,
	}
	provider, model := sessionModel(imported)
	if provider != "" && model != "" {
		p, m := provider, model
		createOpts.Config = &session.EventConfig{Provider: &p, Model: &m}
	}
	owner, err := store.Create(ctx, createOpts)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := owner.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	title := strings.TrimSpace(imported.Title)
	if title == "" {
		title = deriveSessionTitle(imported)
	}
	if title != "" {
		if err := owner.Append(ctx, session.Event{
			Time: eventTime(createdAt, createdAt),
			Payload: session.SessionUpdatePayload{State: &session.StatePatch{
				Title: session.SetField(title),
			}},
		}); err != nil {
			return err
		}
	}

	lastMessageIndex := -1
	for idx, item := range imported.Items {
		if item.Kind == sessionItemMessage && strings.TrimSpace(item.Text) != "" {
			lastMessageIndex = idx
		}
	}
	nowMS := time.Now().UnixMilli()
	msgSeq := 0
	for idx, item := range imported.Items {
		msgSeq++
		text := strings.TrimSpace(item.Text)
		if text == "" {
			continue
		}
		ts := eventTime(item.Time, createdAt)
		if idx == lastMessageIndex && ts < nowMS {
			// Imported history should be visible in the recent session window
			// even when the source transcript is older than 30 days.
			ts = nowMS
		}
		switch item.Kind {
		case sessionItemCompaction:
			snapshot := owner.Snapshot()
			head := snapshot.Head()
			if head == 0 {
				continue
			}
			summaryID := fmt.Sprintf("imp-compact-%d", msgSeq)
			summary := ai.Message{ID: summaryID, Role: ai.RoleUser, Content: ai.TextContent(text)}
			if err := owner.Append(ctx, session.Event{
				Time: ts,
				Payload: session.ContextCompactPayload{
					Summary: summary,
					Through: head,
				},
			}); err != nil {
				return err
			}
		case sessionItemMessage:
			switch item.Role {
			case "user":
				msg := ai.Message{ID: fmt.Sprintf("imp-msg-%d", msgSeq), Role: ai.RoleUser, Content: ai.TextContent(text)}
				if err := owner.Append(ctx, session.Event{
					Time:    ts,
					Payload: session.MessageAppendPayload{Messages: []ai.Message{msg}},
				}); err != nil {
					return err
				}
			case "assistant":
				itemProvider := item.Provider
				itemModel := item.Model
				if itemProvider == "" {
					itemProvider = string(imported.Source)
				}
				if itemProvider == "" {
					itemProvider = "imported"
				}
				if itemModel == "" {
					itemModel = "imported"
				}
				turnID := item.SourceID
				if turnID == "" {
					turnID = fmt.Sprintf("imported-%s-%d", imported.Source, msgSeq)
				}
				snapshot := owner.Snapshot()
				request := &ai.Request{Messages: snapshot.Messages()}
				inference, startErr := owner.StartInference(ctx, session.InferenceOptions{
					Purpose:  session.PurposeTurn,
					TurnID:   turnID,
					Provider: itemProvider,
					Model:    ai.Model{ID: itemModel},
					Request:  request,
				})
				if startErr != nil {
					return startErr
				}
				content := ai.TextContent(text)
				msg := ai.Message{ID: fmt.Sprintf("imp-msg-%d", msgSeq), Role: ai.RoleAssistant, Content: content}
				if finishErr := inference.Finish(ctx, &ai.Response{Content: content, StopReason: ai.StopEndTurn}, nil,
					session.Event{Time: ts, Payload: session.MessageAppendPayload{Messages: []ai.Message{msg}}}); finishErr != nil {
					return finishErr
				}
			}
		}
	}
	return nil
}

func sessionModel(imported *ImportedSession) (provider, model string) {
	for _, item := range imported.Items {
		if item.Kind != sessionItemMessage || item.Role != "assistant" {
			continue
		}
		if model == "" {
			model = item.Model
		}
		if provider == "" {
			provider = item.Provider
		}
	}
	if provider == "" {
		provider = string(imported.Source)
	}
	if provider == "" {
		provider = "imported"
	}
	if model == "" {
		model = "imported"
	}
	return provider, model
}

func eventTime(t, fallback time.Time) int64 {
	if !t.IsZero() {
		return t.UnixMilli()
	}
	if !fallback.IsZero() {
		return fallback.UnixMilli()
	}
	return time.Now().UnixMilli()
}

func deriveSessionTitle(imported *ImportedSession) string {
	if imported == nil {
		return ""
	}
	for _, item := range imported.Items {
		if item.Kind == sessionItemMessage && item.Role == "user" {
			if title := truncateSessionTitle(item.Text, 72); title != "" {
				return title
			}
		}
	}
	for _, item := range imported.Items {
		if item.Kind == sessionItemMessage && item.Role == "assistant" {
			if title := truncateSessionTitle(item.Text, 72); title != "" {
				return title
			}
		}
	}
	if imported.SourceID != "" {
		return "Imported " + string(imported.Source) + " session " + imported.SourceID
	}
	return "Imported session"
}

func truncateSessionTitle(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}
