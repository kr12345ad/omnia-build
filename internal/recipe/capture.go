package recipe

import (
	"fmt"
	"strings"
	"time"
)

// SelectCapture decides what auto-capture should do with one session. It is a
// pure function over CaptureInput so the same state always yields the same
// plan.
//
// Eligibility and target selection, in order:
//  1. A session without an ID is skipped (missing_session).
//  2. Child/subagent sessions (Child or a non-empty ParentID) are skipped
//     (child_session).
//  3. Frozen sessions are skipped (frozen_session).
//  4. Evidence with nothing to learn from is skipped (insufficient_evidence).
//  5. Sessions the host marks captured are skipped (already_captured).
//  6. A session bound to a recipe (newest binding wins, then
//     Session.BoundRecipeID) resolves that recipe: a missing recipe or one
//     whose Source is not auto is skipped (bound_recipe), and a frozen auto
//     recipe is skipped (frozen_recipe).
//  7. Otherwise the session's owned auto recipe (Source auto and
//     SourceSessionID equal to the session ID) is found; a frozen owned recipe
//     is skipped (frozen_recipe).
//  8. With a bound or owned auto target, that recipe is evolved
//     (CaptureEvolve). A session never creates a second recipe for the same
//     source session.
//  9. Otherwise a new auto recipe is proposed (CaptureCreate), unless the
//     store is already at MaxRecipes (recipe_limit). Its name derives from the
//     project name (or project directory basename), falls back to
//     "Workspace Recipe", and gets a numeric suffix when taken.
func SelectCapture(in CaptureInput) CapturePlan {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()

	sid := cleanSessionKey(in.Session.ID)
	if sid == "" {
		return skipPlan(ReasonMissingSession)
	}
	if in.Session.Child || collapseSpace(in.Session.ParentID, 0) != "" {
		return skipPlan(ReasonChildSession)
	}
	if in.Session.Frozen {
		return skipPlan(ReasonFrozenSession)
	}
	if in.Evidence.Empty() {
		return skipPlan(ReasonInsufficientEvidence)
	}
	if in.Session.Captured {
		return skipPlan(ReasonAlreadyCaptured)
	}

	boundID := ""
	if n := len(in.Bindings); n > 0 {
		boundID = strings.TrimSpace(in.Bindings[n-1].RecipeID)
	}
	if boundID == "" {
		boundID = strings.TrimSpace(in.Session.BoundRecipeID)
	}
	var bound *Recipe
	if boundID != "" {
		for _, r := range in.Existing {
			if r != nil && r.ID == boundID {
				bound = r
				break
			}
		}
		if bound == nil || bound.Source != SourceAuto {
			return skipPlan(ReasonBoundRecipe)
		}
		if bound.Frozen {
			return skipPlan(ReasonFrozenRecipe)
		}
	}

	var owned *Recipe
	for _, r := range in.Existing {
		if r == nil || r.Source != SourceAuto || r.SourceSessionID != sid {
			continue
		}
		if owned == nil || r.CreatedAt.Before(owned.CreatedAt) ||
			(r.CreatedAt.Equal(owned.CreatedAt) && r.ID < owned.ID) {
			owned = r
		}
	}

	target := bound
	if target == nil {
		target = owned
	}
	if target != nil {
		if target.Frozen {
			return skipPlan(ReasonFrozenRecipe)
		}
		proposed := evolveRecipe(*target, in, now)
		return CapturePlan{
			Action:   CaptureEvolve,
			Reason:   ReasonEvolved,
			RecipeID: target.ID,
			Recipe:   &proposed,
		}
	}

	if len(in.Existing) >= MaxRecipes {
		return skipPlan(ReasonRecipeLimit)
	}
	proposed := newCapturedRecipe(in, sid, now)
	return CapturePlan{
		Action: CaptureCreate,
		Reason: ReasonCreated,
		Recipe: &proposed,
	}
}

func skipPlan(reason string) CapturePlan {
	return CapturePlan{Action: CaptureSkip, Reason: reason}
}

func newCapturedRecipe(in CaptureInput, sid string, now time.Time) Recipe {
	ev := in.Evidence
	profile := BuildProfile(ev)
	base := deriveRecipeName(ev, in.Project)
	name := uniqueName(base, func(candidate string) bool {
		return existingNameTaken(in.Existing, candidate)
	})
	r := Recipe{
		Name:            name,
		NameSource:      NameSourceAuto,
		CreatedAt:       now,
		UpdatedAt:       now,
		Project:         in.Project,
		Mode:            ev.Mode,
		Agent:           ev.Agent,
		Model:           in.Model,
		Layout:          in.Layout,
		Permissions:     Permissions{AutoApprove: ev.AutoApprove},
		Source:          SourceAuto,
		SourceSessionID: sid,
	}
	profile.Apply(&r)
	if norm, err := Normalize(r); err == nil {
		r = norm
	}
	return r
}

func deriveRecipeName(ev Evidence, project Project) string {
	for _, candidate := range []string{ev.ProjectName, project.Directory} {
		if name := autoNameBase(candidate); name != "" {
			return name
		}
	}
	return defaultAutoName
}

// autoNameBase turns a human project name or a path/URL-ish project location
// into a valid recipe name candidate. It returns "" when nothing usable is
// left.
func autoNameBase(raw string) string {
	s := singleLine(raw, MaxNameLen*2)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.ReplaceAll(s, `\`, "/")
	parts := strings.Split(s, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if p := strings.TrimSpace(parts[i]); p != "" {
			s = p
			break
		}
	}
	s = strings.TrimLeft(s, ".")
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.Trim(strings.Join(strings.Fields(s), " "), "- ")
	if s == "" {
		return ""
	}
	s = strings.TrimSpace(clampRunes(s, MaxNameLen))
	if _, err := normalizeName(s); err != nil {
		return ""
	}
	return s
}

func existingNameTaken(existing []*Recipe, name string) bool {
	for _, r := range existing {
		if r != nil && strings.EqualFold(r.Name, name) {
			return true
		}
	}
	return false
}

func evolveRecipe(existing Recipe, in CaptureInput, now time.Time) Recipe {
	r := cloneRecipe(existing)
	profile := BuildProfile(in.Evidence)
	if profile.Persona != "" {
		r.Persona = mergeLines(r.Persona, profile.Persona)
	}
	if profile.Habits != "" {
		r.Habits = mergeLines(r.Habits, profile.Habits)
	}
	if profile.Conventions != "" {
		r.Conventions = mergeLines(r.Conventions, profile.Conventions)
	}
	if profile.Notes != "" {
		r.Notes = profile.Notes
	}
	r.PinnedContext = mergeLists(r.PinnedContext, profile.PinnedContext)
	r.Permissions.Scopes = mergeLists(r.Permissions.Scopes, profile.Scopes)
	if in.Evidence.AutoApprove {
		r.Permissions.AutoApprove = true
	}
	if mode := collapseSpace(in.Evidence.Mode, MaxModeLen); mode != "" {
		r.Mode = mode
	}
	if agent := collapseSpace(in.Evidence.Agent, MaxAgentLen); agent != "" {
		r.Agent = agent
	}
	if r.Project.Directory == "" && r.Project.Worktree == "" {
		r.Project = in.Project
	}
	if len(r.Layout.Panels) == 0 && r.Layout.Sidebar == "" && r.Layout.Focus == "" {
		r.Layout = in.Layout
	}
	if r.Model.ProviderID == "" && r.Model.ModelID == "" && r.Model.Variant == "" {
		r.Model = in.Model
	}
	r.UpdatedAt = now
	if norm, err := Normalize(r); err == nil {
		r = norm
	}
	return r
}

// mergeLines appends lines from addition that are not already present in
// existing, preserving first-seen order. Duplicate detection ignores leading
// bullet markers so "- X" and "X" are treated as the same statement.
func mergeLines(existing, addition string) string {
	var out []string
	seen := make(map[string]bool)
	for _, block := range []string{existing, addition} {
		for line := range strings.SplitSeq(block, "\n") {
			key := mergeLineKey(line)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, strings.TrimRight(line, " \t"))
		}
	}
	return strings.Join(out, "\n")
}

func mergeLineKey(line string) string {
	key := strings.TrimSpace(line)
	for {
		switch {
		case strings.HasPrefix(key, "- "):
			key = strings.TrimSpace(key[2:])
		case strings.HasPrefix(key, "* "):
			key = strings.TrimSpace(key[2:])
		default:
			return key
		}
	}
}

// ApplyCapture persists a CapturePlan through store: Create for a new recipe,
// Update for an evolved one, and nil for a skip. It is a convenience for hosts
// that want SelectCapture and persistence in one call.
func ApplyCapture(store *Store, plan CapturePlan) (*Recipe, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: store is required", ErrInvalid)
	}
	switch plan.Action {
	case CaptureSkip, "":
		return nil, nil
	case CaptureCreate:
		if plan.Recipe == nil {
			return nil, fmt.Errorf("%w: capture plan has no recipe", ErrInvalid)
		}
		return store.Create(*plan.Recipe)
	case CaptureEvolve:
		if plan.Recipe == nil || strings.TrimSpace(plan.Recipe.ID) == "" {
			return nil, fmt.Errorf("%w: capture plan has no recipe id", ErrInvalid)
		}
		return store.Update(*plan.Recipe)
	default:
		return nil, fmt.Errorf("%w: unknown capture action %q", ErrInvalid, plan.Action)
	}
}
