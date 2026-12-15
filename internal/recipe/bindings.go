package recipe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/infra/atomicfile"
	"github.com/genai-io/san/internal/infra/confdir"
)

// BindingStorePath returns the session binding store path under home.
func BindingStorePath(home string) string {
	return filepath.Join(confdir.Dir(home), "recipe-bindings.json")
}

// NewDefaultBindingStore opens the binding store at ~/.san/recipe-bindings.json.
func NewDefaultBindingStore() (*BindingStore, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return NewBindingStore(BindingStorePath(home))
}

// BindingStore persists per-session recipe binding snapshots. Each session
// holds at most MaxBindingsPerSession (2) bindings in application order, newest
// last; binding the same recipe again replaces its snapshot in place at the
// newest position. Mutations reload the file under an inter-process write lock
// and replace it atomically.
type BindingStore struct {
	mu       sync.RWMutex
	path     string
	sessions map[string][]Binding
	now      func() time.Time
}

type bindingFile struct {
	Version  int                  `json:"version"`
	Sessions map[string][]Binding `json:"sessions"`
}

// NewBindingStore opens (or prepares) the binding store at path. A missing or
// empty file starts empty; malformed entries are rejected individually; a
// top-level parse error or unsupported version is returned.
func NewBindingStore(path string) (*BindingStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: binding store path is required", ErrInvalid)
	}
	sessions, err := loadBindings(path)
	if err != nil {
		return nil, err
	}
	return &BindingStore{
		path:     path,
		sessions: cloneSessionMap(sessions),
		now:      time.Now,
	}, nil
}

// Path returns the file backing the binding store.
func (s *BindingStore) Path() string { return s.path }

func cloneBinding(b Binding) Binding {
	return b
}

func cloneBindings(list []Binding) []Binding {
	if len(list) == 0 {
		return nil
	}
	out := make([]Binding, len(list))
	copy(out, list)
	return out
}

func cloneSessionMap(sessions map[string][]Binding) map[string][]Binding {
	out := make(map[string][]Binding, len(sessions))
	for sid, list := range sessions {
		if cloned := cloneBindings(list); len(cloned) > 0 {
			out[sid] = cloned
		}
	}
	return out
}

// loadBindings reads and normalizes the binding file. Malformed binding
// entries (invalid recipe ID, URL/path-shaped name, missing appliedAt) are
// skipped; more than MaxBindingsPerSession entries keep the newest two; names
// and system snapshots are clamped. Sessions with no valid binding are dropped.
func loadBindings(path string) (map[string][]Binding, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string][]Binding{}, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return map[string][]Binding{}, nil
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: %s must contain a JSON object", ErrInvalid, path)
	}
	var file bindingFile
	if err := json.Unmarshal(trimmed, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if file.Version != 0 && file.Version != storeVersion {
		return nil, fmt.Errorf("%w: %s has version %d", ErrUnsupportedVersion, path, file.Version)
	}

	rawKeys := make([]string, 0, len(file.Sessions))
	for key := range file.Sessions {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)

	out := make(map[string][]Binding, len(file.Sessions))
	for _, rawKey := range rawKeys {
		sid := cleanSessionKey(rawKey)
		if sid == "" {
			continue
		}
		list := out[sid]
		for _, raw := range file.Sessions[rawKey] {
			b, ok := normalizeBinding(raw)
			if !ok {
				continue
			}
			list = replaceBinding(list, b)
			if len(list) > MaxBindingsPerSession {
				list = list[len(list)-MaxBindingsPerSession:]
			}
		}
		if len(list) > 0 {
			out[sid] = list
		}
	}
	return out, nil
}

func normalizeBinding(raw Binding) (Binding, bool) {
	id := strings.TrimSpace(raw.RecipeID)
	if validateID(id) != nil {
		return Binding{}, false
	}
	name, err := normalizeName(raw.Name)
	if err != nil {
		return Binding{}, false
	}
	if raw.AppliedAt.IsZero() {
		return Binding{}, false
	}
	return Binding{
		RecipeID:  id,
		Name:      name,
		System:    multiline(raw.System, MaxBindingSystemLen),
		AppliedAt: raw.AppliedAt.UTC(),
	}, true
}

// replaceBinding removes any existing binding for the same recipe and appends
// b at the end (newest).
func replaceBinding(list []Binding, b Binding) []Binding {
	out := make([]Binding, 0, len(list)+1)
	for _, existing := range list {
		if existing.RecipeID != b.RecipeID {
			out = append(out, existing)
		}
	}
	return append(out, b)
}

func writeBindings(path string, sessions map[string][]Binding) error {
	file := bindingFile{Version: storeVersion, Sessions: make(map[string][]Binding, len(sessions))}
	for sid, list := range cloneSessionMap(sessions) {
		file.Sessions[sid] = list
	}
	return atomicfile.WriteJSON(path, file, 0o600)
}

func (s *BindingStore) withLocked(mutate func(map[string][]Binding) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next map[string][]Binding
	err := atomicfile.WithWriteLock(s.path, func() error {
		loaded, err := loadBindings(s.path)
		if err != nil {
			return err
		}
		changed, err := mutate(loaded)
		if err != nil {
			return err
		}
		if changed {
			if err := writeBindings(s.path, loaded); err != nil {
				return err
			}
		}
		next = loaded
		return nil
	})
	if err != nil {
		return err
	}
	s.sessions = cloneSessionMap(next)
	return nil
}

// Set snapshots recipe onto sessionID as a binding, replacing any earlier
// snapshot for the same recipe. A third distinct recipe for a session returns
// ErrBindingLimit. The returned binding is the stored snapshot.
func (s *BindingStore) Set(sessionID string, recipe Recipe) (Binding, error) {
	sid, err := normalizeSessionID(sessionID)
	if err != nil {
		return Binding{}, err
	}
	norm, err := Normalize(recipe)
	if err != nil {
		return Binding{}, err
	}
	if err := validateID(norm.ID); err != nil {
		return Binding{}, err
	}
	binding := Binding{
		RecipeID:  norm.ID,
		Name:      norm.Name,
		System:    multiline(RecipeSystemPrompt(&norm), MaxBindingSystemLen),
		AppliedAt: s.now().UTC(),
	}
	err = s.withLocked(func(sessions map[string][]Binding) (bool, error) {
		list := sessions[sid]
		replaced := false
		for _, existing := range list {
			if existing.RecipeID == binding.RecipeID {
				replaced = true
				break
			}
		}
		if !replaced && len(list) >= MaxBindingsPerSession {
			return false, fmt.Errorf("%w: session %s already has %d bindings", ErrBindingLimit, sid, MaxBindingsPerSession)
		}
		list = replaceBinding(list, binding)
		sessions[sid] = list
		return true, nil
	})
	if err != nil {
		return Binding{}, err
	}
	return cloneBinding(binding), nil
}

// Clear removes every binding for sessionID. Clearing a session with no
// bindings is a no-op.
func (s *BindingStore) Clear(sessionID string) error {
	sid, err := normalizeSessionID(sessionID)
	if err != nil {
		return err
	}
	return s.withLocked(func(sessions map[string][]Binding) (bool, error) {
		if _, ok := sessions[sid]; !ok {
			return false, nil
		}
		delete(sessions, sid)
		return true, nil
	})
}

// ForSession returns copies of a session's bindings in application order
// (newest last).
func (s *BindingStore) ForSession(sessionID string) []Binding {
	sid := cleanSessionKey(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneBindings(s.sessions[sid])
}

// List returns all session bindings ordered by session ID. Sessions are
// omitted when they have no bindings.
func (s *BindingStore) List() []SessionBinding {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.sessions))
	for sid, list := range s.sessions {
		if len(list) > 0 {
			ids = append(ids, sid)
		}
	}
	slices.Sort(ids)
	out := make([]SessionBinding, 0, len(ids))
	for _, sid := range ids {
		out = append(out, SessionBinding{SessionID: sid, Bindings: cloneBindings(s.sessions[sid])})
	}
	return out
}

// SystemForSession returns the system-prompt snapshot of the most recently
// applied binding for sessionID, or "" when the session has none.
func (s *BindingStore) SystemForSession(sessionID string) string {
	sid := cleanSessionKey(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.sessions[sid]
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1].System
}
