package recipe

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Public limits enforced by normalization, the stores and export/import.
const (
	// MaxRecipes is the maximum number of recipes kept in recipes.json.
	MaxRecipes = 100

	MaxNameLen              = 80
	MaxIDLen                = 64
	MaxProjectPathLen       = 1024
	MaxModeLen              = 64
	MaxAgentLen             = 128
	MaxProviderIDLen        = 128
	MaxModelIDLen           = 128
	MaxVariantLen           = 64
	MaxSkillLen             = 128
	MaxSkills               = 64
	MaxScopeLen             = 256
	MaxScopes               = 64
	MaxPanels               = 32
	MaxPanelLen             = 64
	MaxLayoutLabelLen       = 64
	MaxPinnedContext        = 64
	MaxPinnedContextItemLen = 1024
	MaxPersonaLen           = 4000
	MaxHabitsLen            = 4000
	MaxConventionsLen       = 4000
	MaxNotesLen             = 8000
	MaxAttachmentLen        = 1024
	MaxSessionIDLen         = 256
	MaxSourceSessionIDLen   = 256
	MaxBindingsPerSession   = 2
	MaxBindingSystemLen     = 64 * 1024
	MaxRecipeJSONBytes      = 64 * 1024
	MaxPackRecipes          = 25
	MaxPackBytes            = 512 * 1024
)

const (
	defaultAutoName = "Workspace Recipe"
	storeVersion    = 1
)

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:\S`)
	domainPattern = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}(:\d+)?$`)
)

// Normalize returns a cleaned, clamped copy of r. It rejects malformed
// required fields (missing/invalid name, URL- or path-shaped name, invalid ID,
// unknown Source or NameSource, auto source without a source session, and
// CreatedAt after UpdatedAt). Length and list caps are applied by clamping or
// dropping extras; empty slice fields normalize to nil.
func Normalize(r Recipe) (Recipe, error) {
	out := cloneRecipe(r)

	out.ID = strings.TrimSpace(out.ID)
	if out.ID != "" {
		if err := validateID(out.ID); err != nil {
			return Recipe{}, err
		}
	}

	name, err := normalizeName(out.Name)
	if err != nil {
		return Recipe{}, err
	}
	out.Name = name

	out.Source = Source(strings.ToLower(strings.TrimSpace(string(out.Source))))
	if out.Source == "" {
		out.Source = SourceUser
	}
	switch out.Source {
	case SourceUser, SourceAuto, SourceImported:
	default:
		return Recipe{}, fmt.Errorf("%w: unknown source %q", ErrInvalid, out.Source)
	}

	out.NameSource = NameSource(strings.ToLower(strings.TrimSpace(string(out.NameSource))))
	if out.NameSource == "" {
		if out.Source == SourceAuto {
			out.NameSource = NameSourceAuto
		} else {
			out.NameSource = NameSourceUser
		}
	}
	switch out.NameSource {
	case NameSourceUser, NameSourceAuto:
	default:
		return Recipe{}, fmt.Errorf("%w: unknown nameSource %q", ErrInvalid, out.NameSource)
	}

	if !out.CreatedAt.IsZero() {
		out.CreatedAt = out.CreatedAt.UTC()
	}
	if !out.UpdatedAt.IsZero() {
		out.UpdatedAt = out.UpdatedAt.UTC()
	}
	if !out.CreatedAt.IsZero() && !out.UpdatedAt.IsZero() && out.UpdatedAt.Before(out.CreatedAt) {
		return Recipe{}, fmt.Errorf("%w: updatedAt precedes createdAt", ErrInvalid)
	}

	out.Project.Directory = singleLine(out.Project.Directory, MaxProjectPathLen)
	out.Project.Worktree = singleLine(out.Project.Worktree, MaxProjectPathLen)
	out.Mode = collapseSpace(out.Mode, MaxModeLen)
	out.Agent = collapseSpace(out.Agent, MaxAgentLen)
	out.Model.ProviderID = collapseSpace(out.Model.ProviderID, MaxProviderIDLen)
	out.Model.ModelID = collapseSpace(out.Model.ModelID, MaxModelIDLen)
	out.Model.Variant = collapseSpace(out.Model.Variant, MaxVariantLen)

	out.Permissions.Scopes = normalizeList(out.Permissions.Scopes, MaxScopes, MaxScopeLen, collapseSpace)

	out.Skills = normalizeList(out.Skills, MaxSkills, MaxSkillLen, collapseSpace)

	out.Layout.Panels = normalizeList(out.Layout.Panels, MaxPanels, MaxPanelLen, collapseSpace)
	out.Layout.Sidebar = collapseSpace(out.Layout.Sidebar, MaxLayoutLabelLen)
	out.Layout.Focus = collapseSpace(out.Layout.Focus, MaxLayoutLabelLen)

	out.PinnedContext = normalizeList(out.PinnedContext, MaxPinnedContext, MaxPinnedContextItemLen, singleLine)

	out.Persona = multiline(out.Persona, MaxPersonaLen)
	out.Habits = multiline(out.Habits, MaxHabitsLen)
	out.Conventions = multiline(out.Conventions, MaxConventionsLen)
	out.Notes = multiline(out.Notes, MaxNotesLen)
	out.Attachment = multiline(out.Attachment, MaxAttachmentLen)

	out.SourceSessionID = collapseSpace(out.SourceSessionID, MaxSourceSessionIDLen)
	if out.Source == SourceAuto && out.SourceSessionID == "" {
		return Recipe{}, fmt.Errorf("%w: auto recipe requires sourceSessionId", ErrInvalid)
	}

	return out, nil
}

func cloneRecipe(r Recipe) Recipe {
	r.Skills = slices.Clone(r.Skills)
	r.Permissions.Scopes = slices.Clone(r.Permissions.Scopes)
	r.Layout.Panels = slices.Clone(r.Layout.Panels)
	r.PinnedContext = slices.Clone(r.PinnedContext)
	return r
}

func validateID(id string) error {
	if id == "" {
		return fmt.Errorf("%w: recipe id is required", ErrInvalid)
	}
	if len(id) > MaxIDLen || !idPattern.MatchString(id) {
		return fmt.Errorf("%w: invalid recipe id %q", ErrInvalid, id)
	}
	return nil
}

// normalizeName trims and collapses whitespace, rejects URL- and path-shaped
// names, and clamps the result to MaxNameLen runes.
func normalizeName(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: name contains a NUL byte", ErrInvalid)
	}
	name := collapseSpace(raw, 0)
	if name == "" {
		return "", fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if err := rejectNameShape(name); err != nil {
		return "", err
	}
	name = strings.TrimSpace(clampRunes(name, MaxNameLen))
	if name == "" {
		return "", fmt.Errorf("%w: name is required", ErrInvalid)
	}
	return name, nil
}

// rejectNameShape refuses names that look like paths or URLs so a recipe name
// can never be mistaken for a location by a command or picker.
func rejectNameShape(name string) error {
	switch {
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("%w: name must not contain path separators", ErrInvalid)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("%w: name must not look like a path", ErrInvalid)
	case strings.Contains(name, ".."):
		return fmt.Errorf("%w: name must not look like a path", ErrInvalid)
	case strings.Contains(name, "://"):
		return fmt.Errorf("%w: name must not be a URL", ErrInvalid)
	case schemePattern.MatchString(name):
		return fmt.Errorf("%w: name must not be a URL", ErrInvalid)
	case strings.HasPrefix(strings.ToLower(name), "www."), domainPattern.MatchString(name):
		return fmt.Errorf("%w: name must not be a URL", ErrInvalid)
	}
	return nil
}

// uniqueName returns base when it is free, otherwise base with the first
// numeric suffix (" 2", " 3", ...) whose result is free and still a valid
// name. taken must treat names case-insensitively.
func uniqueName(base string, taken func(string) bool) string {
	if base == "" {
		base = defaultAutoName
	}
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		suffix := " " + strconv.Itoa(i)
		stem := strings.TrimSpace(clampRunes(base, MaxNameLen-utf8.RuneCountInString(suffix)))
		if stem == "" {
			stem = defaultAutoName
		}
		candidate := stem + suffix
		if _, err := normalizeName(candidate); err != nil {
			continue
		}
		if !taken(candidate) {
			return candidate
		}
	}
}

func normalizeSessionID(raw string) (string, error) {
	sid := singleLine(raw, MaxSessionIDLen)
	if sid == "" {
		return "", fmt.Errorf("%w: session id is required", ErrInvalid)
	}
	return sid, nil
}

// cleanSessionKey is the non-erroring form used by read paths.
func cleanSessionKey(raw string) string {
	return singleLine(raw, MaxSessionIDLen)
}

// clampRunes truncates s to at most max runes without splitting UTF-8. A
// non-positive max means no limit.
func clampRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

// singleLine replaces line breaks and tabs with spaces, drops other control
// characters, trims outer whitespace, preserves interior spacing, and clamps.
func singleLine(s string, max int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			// Drop other control characters.
		default:
			b.WriteRune(r)
		}
	}
	return clampRunes(strings.TrimSpace(b.String()), max)
}

// collapseSpace is singleLine with interior whitespace collapsed to one space.
func collapseSpace(s string, max int) string {
	return clampRunes(strings.Join(strings.Fields(singleLine(s, 0)), " "), max)
}

// multiline normalizes line endings, drops control characters except newline,
// trims trailing whitespace per line and outer blank lines, and clamps.
func multiline(s string, max int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteRune('\n')
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			// Drop other control characters.
		default:
			b.WriteRune(r)
		}
	}
	lines := strings.Split(b.String(), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return clampRunes(strings.TrimSpace(strings.Join(lines[start:end], "\n")), max)
}

func normalizeList(items []string, maxItems, maxItemLen int, clean func(string, int) string) []string {
	var out []string
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if len(out) >= maxItems {
			break
		}
		v := clean(item, maxItemLen)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// sortedUnique returns a sorted copy of items with exact duplicates removed.
func sortedUnique(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := slices.Clone(items)
	slices.Sort(out)
	return slices.Compact(out)
}

func mergeLists(existing, addition []string) []string {
	var out []string
	seen := make(map[string]bool, len(existing)+len(addition))
	for _, list := range [][]string{existing, addition} {
		for _, item := range list {
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}
