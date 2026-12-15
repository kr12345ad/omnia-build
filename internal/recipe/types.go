package recipe

import (
	"errors"
	"time"
)

// NameSource records who chose a recipe's name.
type NameSource string

const (
	// NameSourceUser marks a name chosen or edited by the user.
	NameSourceUser NameSource = "user"
	// NameSourceAuto marks a name derived by auto-capture.
	NameSourceAuto NameSource = "auto"
)

// Source records where a recipe came from.
type Source string

const (
	// SourceUser marks a recipe created or edited directly by the user.
	SourceUser Source = "user"
	// SourceAuto marks a recipe captured by auto-learn from a session.
	SourceAuto Source = "auto"
	// SourceImported marks a recipe imported from an exported recipe or pack.
	SourceImported Source = "imported"
)

// Sentinel errors. Validation failures wrap ErrInvalid with the specific
// problem; callers can test any of these with errors.Is.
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

// Project identifies the workspace a recipe belongs to.
type Project struct {
	// Directory is the project directory as captured when the recipe was saved.
	Directory string `json:"directory,omitempty"`
	// Worktree is the optional linked worktree directory.
	Worktree string `json:"worktree,omitempty"`
}

// Model identifies the model selection applied with a recipe.
type Model struct {
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Variant    string `json:"variant,omitempty"`
}

// Permissions captures the approval posture applied with a recipe.
type Permissions struct {
	AutoApprove bool     `json:"autoApprove,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
}

// Layout captures host-defined workspace layout labels. Values are opaque to
// this package; the TUI interprets them when it applies a recipe.
type Layout struct {
	Panels  []string `json:"panels,omitempty"`
	Sidebar string   `json:"sidebar,omitempty"`
	Focus   string   `json:"focus,omitempty"`
}

// Recipe is a saved Workspace Recipe. Times are stored in UTC.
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

// Evidence is the deterministic input for profile derivation. Every field is
// optional; missing evidence never produces a negative preference.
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

// Profile is the model-free working style derived from Evidence. Text fields
// hold newline-separated bullet lines with no timestamp or volatile data.
type Profile struct {
	Persona       string   `json:"persona,omitempty"`
	Habits        string   `json:"habits,omitempty"`
	Conventions   string   `json:"conventions,omitempty"`
	Notes         string   `json:"notes,omitempty"`
	PinnedContext []string `json:"pinnedContext,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
}

// Binding is an immutable snapshot of a recipe applied to one session.
type Binding struct {
	RecipeID  string    `json:"recipeId"`
	Name      string    `json:"name"`
	System    string    `json:"system"`
	AppliedAt time.Time `json:"appliedAt"`
}

// SessionBinding groups a session's bindings in application order (most recent
// last).
type SessionBinding struct {
	SessionID string    `json:"sessionId"`
	Bindings  []Binding `json:"bindings"`
}

// CaptureAction is the decision SelectCapture reaches for one session.
type CaptureAction string

const (
	CaptureSkip   CaptureAction = "skip"
	CaptureCreate CaptureAction = "create"
	CaptureEvolve CaptureAction = "evolve"
)

// Capture decision reasons. They are stable strings so hosts and tests can
// display or branch on them without parsing prose.
const (
	ReasonMissingSession       = "missing_session"
	ReasonChildSession         = "child_session"
	ReasonFrozenSession        = "frozen_session"
	ReasonInsufficientEvidence = "insufficient_evidence"
	ReasonAlreadyCaptured      = "already_captured"
	ReasonFrozenRecipe         = "frozen_recipe"
	ReasonBoundRecipe          = "bound_recipe"
	ReasonRecipeLimit          = "recipe_limit"
	ReasonCreated              = "created"
	ReasonEvolved              = "evolved"
)

// CaptureSession is the session metadata capture selection needs. Hosts must
// not pass subagent or child sessions as candidates.
type CaptureSession struct {
	ID            string `json:"id"`
	ParentID      string `json:"parentId,omitempty"`
	Child         bool   `json:"child,omitempty"`
	Frozen        bool   `json:"frozen,omitempty"`
	Captured      bool   `json:"captured,omitempty"`
	BoundRecipeID string `json:"boundRecipeId,omitempty"`
}

// CaptureInput is everything SelectCapture considers for one session.
// Bindings holds the session's bindings in application order (newest last),
// for example BindingStore.ForSession(sessionID); when empty,
// Session.BoundRecipeID is used.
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

// CapturePlan is the deterministic result of SelectCapture. Recipe is the
// proposed new recipe for CaptureCreate (ID empty; the store assigns it) or
// the evolved recipe for CaptureEvolve (ID set).
type CapturePlan struct {
	Action   CaptureAction `json:"action"`
	Reason   string        `json:"reason"`
	RecipeID string        `json:"recipeId,omitempty"`
	Recipe   *Recipe       `json:"recipe,omitempty"`
}

// Pack is the JSON container for a small recipe pack.
type Pack struct {
	Version int      `json:"version"`
	Recipes []Recipe `json:"recipes"`
}

// ImportResult reports what Store.Import added. Renamed counts recipes whose
// name collided with an existing recipe and received a numeric suffix.
type ImportResult struct {
	Recipes []Recipe `json:"recipes"`
	Renamed int      `json:"renamed"`
}
