---
package: github.com/genai-io/san/internal/recipe
layer: feature
---

# recipe

Saves and applies Workspace Recipes: named snapshots of a workspace's project,
agent, model, permissions, skills, layout and a deterministic profile learned
from session evidence.

## Purpose

A workspace recipe lets a user re-create a working setup and its learned
preferences in another session without retyping it. This package owns the
recipe schema and normalization, the user store at `~/.san/recipes.json`,
model-free profile derivation from session evidence, auto-capture selection,
per-session binding snapshots at `~/.san/recipe-bindings.json`, single-recipe
and small-pack export/import, and the stable system-prompt block attached to a
bound session. It has no TUI, command-registry, tool-registry or session
package dependencies; hosts pass workspace state and evidence in.

The user-facing commands live under `/recipe` (list, show, save, apply,
rename, delete, export, import). Auto-learn is **opt-in** and off by default:
`SelectCapture` is a pure decision function and nothing runs in the
background unless a host explicitly enables capture and persists the plan.

## Contract

```go
package recipe

// Limits enforced by normalization, the stores and export/import.
const (
	MaxRecipes              = 100
	MaxBindingsPerSession   = 2
	MaxRecipeJSONBytes      = 64 * 1024
	MaxPackRecipes          = 25
	MaxPackBytes            = 512 * 1024
	ExportVersion           = 1
)

type NameSource string
const (
	NameSourceUser NameSource = "user"
	NameSourceAuto NameSource = "auto"
)

type Source string
const (
	SourceUser     Source = "user"
	SourceAuto     Source = "auto"
	SourceImported Source = "imported"
)

var (
	ErrNotFound           = errors.New("recipe: not found")
	ErrInvalid            = errors.New("recipe: invalid recipe")
	ErrNameTaken          = errors.New("recipe: name already exists")
	ErrDuplicateID        = errors.New("recipe: duplicate id")
	ErrSourceSessionTaken = errors.New("recipe: source session already has a recipe")
	ErrLimit              = errors.New("recipe: maximum number of recipes reached")
	ErrTooLarge           = errors.New("recipe: payload too large")
	ErrUnsupportedVersion = errors.New("recipe: unsupported schema version")
	ErrBindingLimit       = errors.New("recipe: session binding limit reached")
)

type Project struct {
	Directory string `json:"directory,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
}

type Model struct {
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Variant    string `json:"variant,omitempty"`
}

type Permissions struct {
	AutoApprove bool     `json:"autoApprove,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
}

type Layout struct {
	Panels  []string `json:"panels,omitempty"`
	Sidebar string   `json:"sidebar,omitempty"`
	Focus   string   `json:"focus,omitempty"`
}

type Recipe struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	NameSource      NameSource  `json:"nameSource"`
	CreatedAt       time.Time   `json:"createdAt"`
	UpdatedAt       time.Time   `json:"updatedAt"`
	Project         Project     `json:"project"`
	Mode            string      `json:"mode,omitempty"`
	Agent           string      `json:"agent,omitempty"`
	Model           Model       `json:"model"`
	Permissions     Permissions `json:"permissions"`
	Skills          []string    `json:"skills,omitempty"`
	Layout          Layout      `json:"layout"`
	PinnedContext   []string    `json:"pinnedContext,omitempty"`
	Persona         string      `json:"persona,omitempty"`
	Habits          string      `json:"habits,omitempty"`
	Conventions     string      `json:"conventions,omitempty"`
	Notes           string      `json:"notes,omitempty"`
	Attachment      string      `json:"attachment,omitempty"`
	Source          Source      `json:"source"`
	Frozen          bool        `json:"frozen,omitempty"`
	SourceSessionID string      `json:"sourceSessionId,omitempty"`
}

type Evidence struct {
	Prompts      []string `json:"prompts,omitempty"`
	Files        []string `json:"files,omitempty"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
	ProjectFiles []string `json:"projectFiles,omitempty"`
	Commands     []string `json:"commands,omitempty"`
	Commits      []string `json:"commits,omitempty"`
	AutoApprove  bool     `json:"autoApprove,omitempty"`
	Terminal     bool     `json:"terminal,omitempty"`
	LocalOnly    bool     `json:"localOnly,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	ProjectName  string   `json:"projectName,omitempty"`
}

type Profile struct {
	Persona       string   `json:"persona,omitempty"`
	Habits        string   `json:"habits,omitempty"`
	Conventions   string   `json:"conventions,omitempty"`
	Notes         string   `json:"notes,omitempty"`
	PinnedContext []string `json:"pinnedContext,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
}

type Binding struct {
	RecipeID  string    `json:"recipeId"`
	Name      string    `json:"name"`
	System    string    `json:"system"`
	AppliedAt time.Time `json:"appliedAt"`
}

type SessionBinding struct {
	SessionID string    `json:"sessionId"`
	Bindings  []Binding `json:"bindings"`
}

type CaptureAction string
const (
	CaptureSkip   CaptureAction = "skip"
	CaptureCreate CaptureAction = "create"
	CaptureEvolve CaptureAction = "evolve"
)

type CaptureSession struct {
	ID            string `json:"id"`
	ParentID      string `json:"parentId,omitempty"`
	Child         bool   `json:"child,omitempty"`
	Frozen        bool   `json:"frozen,omitempty"`
	Captured      bool   `json:"captured,omitempty"`
	BoundRecipeID string `json:"boundRecipeId,omitempty"`
}

type CaptureInput struct {
	Session  CaptureSession
	Evidence Evidence
	Project  Project
	Layout   Layout
	Model    Model
	Bindings []Binding
	Existing []*Recipe
	Now      time.Time
}

type CapturePlan struct {
	Action   CaptureAction `json:"action"`
	Reason   string        `json:"reason"`
	RecipeID string        `json:"recipeId,omitempty"`
	Recipe   *Recipe       `json:"recipe,omitempty"`
}

type Pack struct {
	Version int      `json:"version"`
	Recipes []Recipe `json:"recipes"`
}

type ImportResult struct {
	Recipes []Recipe `json:"recipes"`
	Renamed int      `json:"renamed"`
}

// Recipe store (~/.san/recipes.json)
type Store struct{ /* unexported fields */ }
func StorePath(home string) string
func NewStore(path string) (*Store, error)
func NewDefaultStore() (*Store, error)
func (s *Store) Path() string
func (s *Store) Create(input Recipe) (*Recipe, error)
func (s *Store) Update(input Recipe) (*Recipe, error)
func (s *Store) Delete(id string) error
func (s *Store) Rename(id, name string) (*Recipe, error)
func (s *Store) Get(id string) (*Recipe, bool)
func (s *Store) GetByName(name string) (*Recipe, bool)
func (s *Store) List() []*Recipe
func (s *Store) Import(data []byte) (ImportResult, error)

// Session binding store (~/.san/recipe-bindings.json)
type BindingStore struct{ /* unexported fields */ }
func BindingStorePath(home string) string
func NewBindingStore(path string) (*BindingStore, error)
func NewDefaultBindingStore() (*BindingStore, error)
func (s *BindingStore) Path() string
func (s *BindingStore) Set(sessionID string, recipe Recipe) (Binding, error)
func (s *BindingStore) Clear(sessionID string) error
func (s *BindingStore) ForSession(sessionID string) []Binding
func (s *BindingStore) List() []SessionBinding
func (s *BindingStore) SystemForSession(sessionID string) string

// Normalization, profiles, capture, prompt and transfer
func Normalize(r Recipe) (Recipe, error)
func (ev Evidence) Empty() bool
func BuildProfile(ev Evidence) Profile
func (p Profile) Apply(r *Recipe)
func RecipeSystemPrompt(r *Recipe) string
func SelectCapture(in CaptureInput) CapturePlan
func ApplyCapture(store *Store, plan CapturePlan) (*Recipe, error)
func ExportRecipe(r Recipe) ([]byte, error)
func ExportPack(recipes []Recipe) ([]byte, error)
func ImportJSON(data []byte) ([]Recipe, error)
```

Capture reason strings are exported constants (`ReasonChildSession`,
`ReasonFrozenSession`, `ReasonInsufficientEvidence`, `ReasonAlreadyCaptured`,
`ReasonFrozenRecipe`, `ReasonBoundRecipe`, `ReasonRecipeLimit`,
`ReasonMissingSession`, `ReasonCreated`, `ReasonEvolved`). Normalization and
length limits for individual fields are exported as `MaxNameLen`,
`MaxPersonaLen`, `MaxNotesLen`, `MaxSkills`, and related constants in
`normalize.go`.

### Contract Rules

The package exposes concrete `*Store` and `*BindingStore` types; there is one
implementation of each and no producer-side interfaces. Consumers narrow to the
methods they need. Stores are constructed explicitly and injected by the host;
there is no package singleton.

## Internals

- `types.go` defines the schema; `normalize.go` enforces it. `Normalize`
  collapses whitespace, strips control characters, normalizes CRLF, clamps
  lengths and list counts, dedupes slices, defaults `Source`/`NameSource`,
  rejects URL- and path-shaped names (`a/b`, `../x`, `.hidden`, `example.com`,
  `https://…`, `C:\…`), rejects invalid IDs and requires a source session on
  auto recipes.
- `Store` keeps an in-memory snapshot for reads. Every mutation takes the
  in-process mutex, then `atomicfile.WithWriteLock` on `recipes.json`, reloads
  the latest file, applies one change, writes through `atomicfile.WriteJSON`
  and swaps the snapshot only after the write succeeds. Names are unique
  case-insensitively; a source session can own at most one recipe; the store
  caps at `MaxRecipes`. On load, malformed entries are rejected individually
  (bad JSON shape, bad ID/name, URL/path names, unknown enums, duplicate IDs or
  source sessions), valid entries are clamped, and at most 100 are kept. A
  corrupt top-level file or unsupported version is an error, never silently
  overwritten.
- `BuildProfile` (`profile.go`) is deterministic and model-free: it selects
  fixed statements from evidence, sorts every derived collection, and never
  echoes raw prompt text. Persona covers response style and dominant intent,
  Habits cover commands/terminal/auto-approve/local-only/scopes/agent/mode,
  Conventions cover languages, manifests, docs, test layout and commit style,
  Notes summarize evidence counts, and `PinnedContext` lists well-known root
  docs in priority order. `RecipeSystemPrompt` renders a stable block from the
  recipe's name, workspace settings and profile text only (no IDs, timestamps,
  provenance or frozen state; slices are sorted).
- `SelectCapture` (`capture.go`) is pure. It skips missing IDs, child/subagent
  sessions, frozen sessions, empty evidence, sessions marked captured, and
  bound recipes that are missing, non-auto or frozen. A session's newest
  binding wins over `BoundRecipeID`, and a bound or owned auto recipe is evolved
  in place; an owned auto recipe is matched by `SourceSessionID`. New recipes
  take their name from the project name or directory basename with a numeric
  suffix on collision. `ApplyCapture` persists the plan through `Create` or
  `Update`.
- `BindingStore` (`bindings.go`) stores ordered per-session binding snapshots
  (`RecipeID`, `Name`, `System`, `AppliedAt`), at most 2 per session. `Set`
  snapshots `RecipeSystemPrompt` at apply time; re-applying the same recipe
  refreshes the snapshot in place and moves it to newest. A third distinct
  recipe returns `ErrBindingLimit`. `Clear` removes a session's bindings,
  `SystemForSession` returns the newest snapshot's system block, and `List` is
  sorted by session ID. Writes use the same lock, reload and atomic replace
  pattern as the recipe store; malformed binding entries are skipped on load
  and excess entries keep the newest two.
- `transfer.go` exports a bare recipe (`ExportRecipe`) or a versioned `Pack`
  (`ExportPack`) and parses either in `ImportJSON`/`Store.Import`. Caps:
  64 KiB per recipe, 25 recipes and 512 KiB per pack. `Store.Import` assigns
  fresh IDs, sets `SourceImported`, clears source-session provenance, suffixes
  colliding names, and rejects the whole import without writing if any entry
  is invalid or the store would exceed 100 recipes.

## Lifecycle

- Construction: hosts call `NewDefaultStore()`/`NewBindingStore(path)` (or the
  test/path constructors) once per host or command. Stores have no background
  goroutines and no package-level state; each instance is goroutine-safe
  (mutex-guarded reads, locked read-modify-write for mutations) and
  cross-process-safe through `atomicfile.WithWriteLock`. Reads return copies;
  the in-memory snapshot refreshes on each mutation and on construction.
- Bindings are snapshots: editing or deleting a recipe does not change a
  session's applied system block until the host calls `Set` again or `Clear`.
  Applying a recipe in a host means `BindingStore.Set(sessionID, recipe)` and
  including `SystemForSession(sessionID)` in the session's system prompt;
  clearing or replacing a session calls `Clear` or `Set` and refreshes the
  prompt from the new snapshot.
- Capture: a host builds `CaptureInput` from the session metadata, evidence and
  `store.List()`/`bindings.ForSession`, calls `SelectCapture`, and persists with
  `ApplyCapture`. The selection function is deterministic and safe to call at
  turn end or on demand. Nothing in this package starts a capture automatically.
- Host wiring: `/recipe` commands are registered in the TUI and bind recipes
  through the session binding store. The TUI registers a `recipe` reminder
  provider that returns `SystemForSession`, so a bound recipe is appended as a
  stable tail block on the next message. Auto-learn is **on by default**: once a
  session reaches 6 user prompts (configurable with `/recipe auto <N>` or
  `recipe.afterMessages` in settings.json; `/recipe auto off` disables it), the
  host calls `SelectCapture` and `ApplyCapture` from the completed turn and
  notifies the user that the recipe was learned. The preference persists in
  user settings. Subagent/child sessions are skipped, a session captures at most
  one recipe, and a manually bound recipe suppresses automatic capture.
  Remaining work: a profile/notes editor and model-assisted profile refinement.

## Tests

```
internal/recipe/normalize_test.go — field clamping, whitespace/CRLF cleanup, defaults, valid names, URL/path rejection.
internal/recipe/store_test.go     — CRUD, rename, provenance, limits, uniqueness, load rejection/clamping, corruption and cross-instance writes.
internal/recipe/profile_test.go   — deterministic derivation, style/convention/habit rules, prompt non-echo, Profile.Apply.
internal/recipe/capture_test.go   — create/evolve/skip selection, bound vs owned recipes, naming, one recipe per source session, ApplyCapture.
internal/recipe/bindings_test.go  — snapshot and SystemForSession behavior, 2-binding limit, persistence/load normalization, cross-instance Clear/Set.
internal/recipe/prompt_test.go    — exact stable RecipeSystemPrompt output, order/volatile-field independence, optional fields.
internal/recipe/transfer_test.go  — single/pack export-import round trips, name collisions, atomic limit failures, size/count caps, malformed inputs.
```

## See Also

- Code: `internal/recipe/`
- Related packages: [`command.md`](command.md) (planned `/recipe` commands), [`session.md`](session.md), [`setting.md`](setting.md), [`skill.md`](skill.md)
- Reference: [`guides/slash-commands.md`](../guides/slash-commands.md)
- Layer: `feature`
