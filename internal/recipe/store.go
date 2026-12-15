package recipe

import (
	"bytes"
	"crypto/rand"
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

// StorePath returns the user recipe store path under home.
func StorePath(home string) string {
	return filepath.Join(confdir.Dir(home), "recipes.json")
}

// NewDefaultStore opens the user recipe store at ~/.san/recipes.json.
func NewDefaultStore() (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return NewStore(StorePath(home))
}

// Store is the JSON-backed recipe store. Every mutation reloads the file under
// an inter-process write lock, applies one change and atomically replaces it,
// so concurrent San processes cannot drop each other's edits.
type Store struct {
	mu      sync.RWMutex
	path    string
	recipes map[string]Recipe
	now     func() time.Time
	newID   func() string
}

type recipeFile struct {
	Version int               `json:"version"`
	Recipes []json.RawMessage `json:"recipes"`
}

type recipeFileWrite struct {
	Version int      `json:"version"`
	Recipes []Recipe `json:"recipes"`
}

type recipeState struct {
	list  []Recipe
	index map[string]int
}

// NewStore opens (or prepares) the recipe store at path. A missing or empty
// file starts empty. A top-level parse error or unsupported version is
// returned so callers do not overwrite a damaged file.
func NewStore(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: store path is required", ErrInvalid)
	}
	recipes, err := loadRecipes(path)
	if err != nil {
		return nil, err
	}
	return &Store{
		path:    path,
		recipes: indexRecipes(recipes),
		now:     time.Now,
		newID:   newRecipeID,
	}, nil
}

// Path returns the file backing the store.
func (s *Store) Path() string { return s.path }

func newRecipeID() string {
	return "rcp_" + strings.ToLower(rand.Text()[:16])
}

func indexRecipes(recipes []Recipe) map[string]Recipe {
	out := make(map[string]Recipe, len(recipes))
	for _, r := range recipes {
		out[r.ID] = cloneRecipe(r)
	}
	return out
}

func newRecipeState(list []Recipe) *recipeState {
	st := &recipeState{list: list}
	st.rebuild()
	return st
}

func (st *recipeState) rebuild() {
	st.index = make(map[string]int, len(st.list))
	for i, r := range st.list {
		st.index[r.ID] = i
	}
}

func (st *recipeState) nameTaken(name, exceptID string) bool {
	for _, r := range st.list {
		if r.ID == exceptID {
			continue
		}
		if strings.EqualFold(r.Name, name) {
			return true
		}
	}
	return false
}

func (st *recipeState) sourceSessionTaken(sessionID, exceptID string) bool {
	if sessionID == "" {
		return false
	}
	for _, r := range st.list {
		if r.ID != exceptID && r.SourceSessionID == sessionID {
			return true
		}
	}
	return false
}

// loadRecipes reads the store file and returns accepted, normalized entries in
// file order. Malformed entries (bad JSON shape, missing/invalid ID or name,
// URL- or path-shaped names, invalid enum values, duplicate IDs or duplicate
// source sessions) are rejected individually; accepted entries are clamped by
// Normalize and capped at MaxRecipes.
func loadRecipes(path string) ([]Recipe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: %s must contain a JSON object", ErrInvalid, path)
	}
	var file recipeFile
	if err := json.Unmarshal(trimmed, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if file.Version != 0 && file.Version != storeVersion {
		return nil, fmt.Errorf("%w: %s has version %d", ErrUnsupportedVersion, path, file.Version)
	}

	var out []Recipe
	seenIDs := make(map[string]bool, len(file.Recipes))
	seenSessions := make(map[string]bool, len(file.Recipes))
	for _, raw := range file.Recipes {
		if len(out) >= MaxRecipes {
			break
		}
		if len(bytes.TrimSpace(raw)) > MaxRecipeJSONBytes {
			continue
		}
		var r Recipe
		if err := json.Unmarshal(raw, &r); err != nil {
			continue
		}
		norm, err := Normalize(r)
		if err != nil || norm.ID == "" {
			continue
		}
		if seenIDs[norm.ID] {
			continue
		}
		if norm.SourceSessionID != "" && seenSessions[norm.SourceSessionID] {
			continue
		}
		seenIDs[norm.ID] = true
		if norm.SourceSessionID != "" {
			seenSessions[norm.SourceSessionID] = true
		}
		out = append(out, norm)
	}
	return out, nil
}

func writeRecipes(path string, recipes []Recipe) error {
	sorted := slices.Clone(recipes)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})
	if sorted == nil {
		sorted = []Recipe{}
	}
	return atomicfile.WriteJSON(path, recipeFileWrite{Version: storeVersion, Recipes: sorted}, 0o600)
}

// withLocked serializes a read-modify-write against path across goroutines and
// processes. The in-memory snapshot is replaced only after the write succeeds.
func (s *Store) withLocked(mutate func(*recipeState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next []Recipe
	err := atomicfile.WithWriteLock(s.path, func() error {
		loaded, err := loadRecipes(s.path)
		if err != nil {
			return err
		}
		st := newRecipeState(loaded)
		if err := mutate(st); err != nil {
			return err
		}
		if len(st.list) > MaxRecipes {
			return fmt.Errorf("%w: limit is %d", ErrLimit, MaxRecipes)
		}
		if err := writeRecipes(s.path, st.list); err != nil {
			return err
		}
		next = st.list
		return nil
	})
	if err != nil {
		return err
	}
	s.recipes = indexRecipes(next)
	return nil
}

// Create validates and stores a new recipe, assigning an ID when input.ID is
// empty and stamping CreatedAt/UpdatedAt with the store clock. Names are
// unique case-insensitively and a source session can own only one recipe.
func (s *Store) Create(input Recipe) (*Recipe, error) {
	r := cloneRecipe(input)
	if strings.TrimSpace(r.ID) == "" {
		r.ID = s.newID()
	}
	now := s.now().UTC()
	r.CreatedAt = now
	r.UpdatedAt = now
	norm, err := Normalize(r)
	if err != nil {
		return nil, err
	}
	if err := validateID(norm.ID); err != nil {
		return nil, err
	}
	var created Recipe
	err = s.withLocked(func(st *recipeState) error {
		if len(st.list) >= MaxRecipes {
			return fmt.Errorf("%w: limit is %d", ErrLimit, MaxRecipes)
		}
		if _, exists := st.index[norm.ID]; exists {
			return fmt.Errorf("%w: %s", ErrDuplicateID, norm.ID)
		}
		if st.nameTaken(norm.Name, "") {
			return fmt.Errorf("%w: %q", ErrNameTaken, norm.Name)
		}
		if st.sourceSessionTaken(norm.SourceSessionID, "") {
			return fmt.Errorf("%w: %s", ErrSourceSessionTaken, norm.SourceSessionID)
		}
		st.list = append(st.list, norm)
		st.rebuild()
		created = cloneRecipe(norm)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// Update replaces an existing recipe. Identity and provenance (ID, CreatedAt,
// Source, SourceSessionID) are preserved from the stored recipe; UpdatedAt is
// stamped with the store clock, and a name change marks NameSource as user.
func (s *Store) Update(input Recipe) (*Recipe, error) {
	id := strings.TrimSpace(input.ID)
	if err := validateID(id); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	var updated Recipe
	err := s.withLocked(func(st *recipeState) error {
		idx, ok := st.index[id]
		if !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		existing := st.list[idx]
		r := cloneRecipe(input)
		r.ID = existing.ID
		r.CreatedAt = existing.CreatedAt
		r.UpdatedAt = maxTime(now, existing.CreatedAt)
		r.Source = existing.Source
		r.SourceSessionID = existing.SourceSessionID
		if strings.TrimSpace(string(r.NameSource)) == "" {
			r.NameSource = existing.NameSource
		}
		norm, err := Normalize(r)
		if err != nil {
			return err
		}
		if norm.Name != existing.Name {
			norm.NameSource = NameSourceUser
		}
		if st.nameTaken(norm.Name, norm.ID) {
			return fmt.Errorf("%w: %q", ErrNameTaken, norm.Name)
		}
		if st.sourceSessionTaken(norm.SourceSessionID, norm.ID) {
			return fmt.Errorf("%w: %s", ErrSourceSessionTaken, norm.SourceSessionID)
		}
		st.list[idx] = norm
		updated = cloneRecipe(norm)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// Delete removes a recipe by ID.
func (s *Store) Delete(id string) error {
	id = strings.TrimSpace(id)
	if err := validateID(id); err != nil {
		return err
	}
	return s.withLocked(func(st *recipeState) error {
		idx, ok := st.index[id]
		if !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		st.list = append(st.list[:idx], st.list[idx+1:]...)
		st.rebuild()
		return nil
	})
}

// Rename changes a recipe's name, marks NameSource as user and stamps
// UpdatedAt. URL- and path-shaped names and duplicate names are rejected.
func (s *Store) Rename(id, name string) (*Recipe, error) {
	id = strings.TrimSpace(id)
	if err := validateID(id); err != nil {
		return nil, err
	}
	normName, err := normalizeName(name)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	var updated Recipe
	err = s.withLocked(func(st *recipeState) error {
		idx, ok := st.index[id]
		if !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		r := cloneRecipe(st.list[idx])
		if st.nameTaken(normName, id) {
			return fmt.Errorf("%w: %q", ErrNameTaken, normName)
		}
		r.Name = normName
		r.NameSource = NameSourceUser
		r.UpdatedAt = maxTime(now, r.CreatedAt)
		norm, err := Normalize(r)
		if err != nil {
			return err
		}
		st.list[idx] = norm
		updated = cloneRecipe(norm)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// Get returns a copy of the recipe with the given ID.
func (s *Store) Get(id string) (*Recipe, bool) {
	id = strings.TrimSpace(id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.recipes[id]
	if !ok {
		return nil, false
	}
	cp := cloneRecipe(r)
	return &cp, true
}

// GetByName returns a copy of the recipe whose name matches case-insensitively.
func (s *Store) GetByName(name string) (*Recipe, bool) {
	want := strings.Join(strings.Fields(name), " ")
	if want == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.recipes {
		if strings.EqualFold(r.Name, want) {
			cp := cloneRecipe(r)
			return &cp, true
		}
	}
	return nil, false
}

// List returns copies of all recipes ordered by UpdatedAt descending, then
// case-insensitive name, then ID.
func (s *Store) List() []*Recipe {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Recipe, 0, len(s.recipes))
	for _, r := range s.recipes {
		cp := cloneRecipe(r)
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li != lj {
			return li < lj
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
