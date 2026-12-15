package recipe

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeClampsLengthsAndDeduplicates(t *testing.T) {
	r := Recipe{
		ID:   "rcp_clamp",
		Name: strings.Repeat("a", MaxNameLen+20),
		Project: Project{
			Directory: strings.Repeat("d", MaxProjectPathLen+10),
		},
		Mode:  strings.Repeat("m", MaxModeLen+10),
		Agent: strings.Repeat("a", MaxAgentLen+10),
		Model: Model{
			ProviderID: strings.Repeat("p", MaxProviderIDLen+10),
			ModelID:    strings.Repeat("m", MaxModelIDLen+10),
			Variant:    strings.Repeat("v", MaxVariantLen+10),
		},
		Persona:     strings.Repeat("p", MaxPersonaLen+10),
		Habits:      strings.Repeat("h", MaxHabitsLen+10),
		Conventions: strings.Repeat("c", MaxConventionsLen+10),
		Notes:       strings.Repeat("n", MaxNotesLen+10),
		Attachment:  strings.Repeat("x", MaxAttachmentLen+10),
		Layout: Layout{
			Sidebar: strings.Repeat("s", MaxLayoutLabelLen+10),
			Focus:   strings.Repeat("f", MaxLayoutLabelLen+10),
		},
	}
	for i := range MaxSkills + 10 {
		r.Skills = append(r.Skills, fmt.Sprintf("skill-%d", i))
	}
	for i := range MaxScopes + 10 {
		r.Permissions.Scopes = append(r.Permissions.Scopes, fmt.Sprintf("scope-%d", i))
	}
	for i := range MaxPanels + 10 {
		r.Layout.Panels = append(r.Layout.Panels, fmt.Sprintf("panel-%d", i))
	}
	for i := range MaxPinnedContext + 10 {
		r.PinnedContext = append(r.PinnedContext, strings.Repeat(fmt.Sprintf("item-%d", i), 200))
	}

	norm, err := Normalize(r)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if got := len([]rune(norm.Name)); got != MaxNameLen {
		t.Errorf("name runes = %d, want %d", got, MaxNameLen)
	}
	if got := len([]rune(norm.Project.Directory)); got != MaxProjectPathLen {
		t.Errorf("directory runes = %d, want %d", got, MaxProjectPathLen)
	}
	if got := len([]rune(norm.Mode)); got != MaxModeLen {
		t.Errorf("mode runes = %d, want %d", got, MaxModeLen)
	}
	if got := len([]rune(norm.Agent)); got != MaxAgentLen {
		t.Errorf("agent runes = %d, want %d", got, MaxAgentLen)
	}
	if got := len([]rune(norm.Model.ProviderID)); got != MaxProviderIDLen {
		t.Errorf("provider runes = %d, want %d", got, MaxProviderIDLen)
	}
	if got := len([]rune(norm.Model.ModelID)); got != MaxModelIDLen {
		t.Errorf("model runes = %d, want %d", got, MaxModelIDLen)
	}
	if got := len([]rune(norm.Model.Variant)); got != MaxVariantLen {
		t.Errorf("variant runes = %d, want %d", got, MaxVariantLen)
	}
	if got := len([]rune(norm.Persona)); got != MaxPersonaLen {
		t.Errorf("persona runes = %d, want %d", got, MaxPersonaLen)
	}
	if got := len([]rune(norm.Habits)); got != MaxHabitsLen {
		t.Errorf("habits runes = %d, want %d", got, MaxHabitsLen)
	}
	if got := len([]rune(norm.Conventions)); got != MaxConventionsLen {
		t.Errorf("conventions runes = %d, want %d", got, MaxConventionsLen)
	}
	if got := len([]rune(norm.Notes)); got != MaxNotesLen {
		t.Errorf("notes runes = %d, want %d", got, MaxNotesLen)
	}
	if got := len([]rune(norm.Attachment)); got != MaxAttachmentLen {
		t.Errorf("attachment runes = %d, want %d", got, MaxAttachmentLen)
	}
	if got := len([]rune(norm.Layout.Sidebar)); got != MaxLayoutLabelLen {
		t.Errorf("sidebar runes = %d, want %d", got, MaxLayoutLabelLen)
	}
	if got := len([]rune(norm.Layout.Focus)); got != MaxLayoutLabelLen {
		t.Errorf("focus runes = %d, want %d", got, MaxLayoutLabelLen)
	}
	if len(norm.Skills) != MaxSkills {
		t.Errorf("skills = %d, want %d", len(norm.Skills), MaxSkills)
	}
	if len(norm.Permissions.Scopes) != MaxScopes {
		t.Errorf("scopes = %d, want %d", len(norm.Permissions.Scopes), MaxScopes)
	}
	if len(norm.Layout.Panels) != MaxPanels {
		t.Errorf("panels = %d, want %d", len(norm.Layout.Panels), MaxPanels)
	}
	if len(norm.PinnedContext) != MaxPinnedContext {
		t.Errorf("pinned context = %d, want %d", len(norm.PinnedContext), MaxPinnedContext)
	}
	for i, item := range norm.PinnedContext {
		if got := len([]rune(item)); got != MaxPinnedContextItemLen {
			t.Fatalf("pinned item %d runes = %d, want %d", i, got, MaxPinnedContextItemLen)
		}
	}

	// Rune-aware clamping keeps multi-byte UTF-8 valid.
	multi := Recipe{Name: strings.Repeat("é", MaxNameLen+5), Notes: strings.Repeat("界", 10)}
	normMulti, err := Normalize(multi)
	if err != nil {
		t.Fatalf("Normalize multi-byte: %v", err)
	}
	if got := len([]rune(normMulti.Name)); got != MaxNameLen {
		t.Errorf("multi-byte name runes = %d, want %d", got, MaxNameLen)
	}
	if !strings.HasPrefix(strings.ToLower(normMulti.Name), "é") {
		t.Errorf("multi-byte name corrupted: %q", normMulti.Name)
	}

	clean := Recipe{
		Name:   "  My \t  Recipe \n",
		Skills: []string{" a ", "a", "", "  ", "b"},
		Permissions: Permissions{
			Scopes: []string{" edit ", "edit", "bash"},
		},
		Layout:        Layout{Panels: []string{"chat", " chat ", "terminal"}},
		PinnedContext: []string{" AGENTS.md ", "AGENTS.md", "README.md"},
		Persona:       "\r\n- line one  \r\n\r\n- line two\r\n\r\n",
		Habits:        "\tuse\ttabs",
		Attachment:    "  note\ttext\r\nsecond line  ",
		CreatedAt:     time.Date(2026, 12, 14, 10, 0, 0, 0, time.FixedZone("x", 3600)),
	}
	clean, err = Normalize(clean)
	if err != nil {
		t.Fatalf("Normalize clean: %v", err)
	}
	if clean.Name != "My Recipe" {
		t.Errorf("name = %q, want %q", clean.Name, "My Recipe")
	}
	if !slices.Equal(clean.Skills, []string{"a", "b"}) {
		t.Errorf("skills = %v", clean.Skills)
	}
	if !slices.Equal(clean.Permissions.Scopes, []string{"edit", "bash"}) {
		t.Errorf("scopes = %v", clean.Permissions.Scopes)
	}
	if !slices.Equal(clean.Layout.Panels, []string{"chat", "terminal"}) {
		t.Errorf("panels = %v", clean.Layout.Panels)
	}
	if !slices.Equal(clean.PinnedContext, []string{"AGENTS.md", "README.md"}) {
		t.Errorf("pinned context = %v", clean.PinnedContext)
	}
	if clean.Persona != "- line one\n\n- line two" {
		t.Errorf("persona = %q", clean.Persona)
	}
	if clean.Attachment != "note text\nsecond line" {
		t.Errorf("attachment = %q", clean.Attachment)
	}
	if clean.CreatedAt.Location() != time.UTC {
		t.Errorf("createdAt location = %v, want UTC", clean.CreatedAt.Location())
	}
}

func TestNormalizeDefaults(t *testing.T) {
	defaults, err := Normalize(Recipe{Name: "Plain"})
	if err != nil {
		t.Fatalf("Normalize defaults: %v", err)
	}
	if defaults.Source != SourceUser || defaults.NameSource != NameSourceUser {
		t.Errorf("defaults = source %q nameSource %q", defaults.Source, defaults.NameSource)
	}

	auto, err := Normalize(Recipe{
		Name:            "Auto",
		Source:          "AUTO",
		SourceSessionID: "  sess-1  ",
		Skills:          []string{" ", ""},
	})
	if err != nil {
		t.Fatalf("Normalize auto: %v", err)
	}
	if auto.Source != SourceAuto || auto.NameSource != NameSourceAuto {
		t.Errorf("auto = source %q nameSource %q", auto.Source, auto.NameSource)
	}
	if auto.SourceSessionID != "sess-1" {
		t.Errorf("sourceSessionId = %q", auto.SourceSessionID)
	}
	if auto.Skills != nil {
		t.Errorf("empty skills = %#v, want nil", auto.Skills)
	}
}

func TestNormalizeAcceptsValidNames(t *testing.T) {
	for _, name := range []string{
		"Review PR",
		"Fix: bug",
		"v1.2",
		"Go 1.26 notes",
		"plan(2)",
		"Ship it!",
	} {
		if _, err := Normalize(Recipe{Name: name}); err != nil {
			t.Errorf("Normalize name %q = %v, want nil", name, err)
		}
	}
}

func TestNormalizeRejectsMalformed(t *testing.T) {
	cases := map[string]Recipe{
		"empty name":              {Name: "   "},
		"url https":               {Name: "https://example.com/x"},
		"url http":                {Name: "http://example.com"},
		"url www":                 {Name: "www.example.com"},
		"url domain":              {Name: "example.com"},
		"url mailto":              {Name: "mailto:user@example.com"},
		"url file":                {Name: "file:///tmp/x"},
		"windows path":            {Name: `C:\repo`},
		"windows drive":           {Name: "C:/repo"},
		"absolute path":           {Name: "/abs/path"},
		"relative path":           {Name: "a/b"},
		"backslash path":          {Name: `a\b`},
		"parent traversal":        {Name: "../escape"},
		"dot name":                {Name: ".hidden"},
		"embedded traversal":      {Name: "foo..bar"},
		"nul in name":             {Name: "bad\x00name"},
		"unknown source":          {Name: "X", Source: "magic"},
		"auto without session":    {Name: "X", Source: SourceAuto},
		"unknown name source":     {Name: "X", NameSource: "robot"},
		"updated before created":  {Name: "X", CreatedAt: time.Unix(200, 0), UpdatedAt: time.Unix(100, 0)},
		"invalid id space":        {Name: "X", ID: "has space"},
		"invalid id slash":        {Name: "X", ID: "a/b"},
		"invalid id traversal":    {Name: "X", ID: "../x"},
		"invalid id leading dash": {Name: "X", ID: "-leading"},
		"invalid id too long":     {Name: "X", ID: strings.Repeat("a", MaxIDLen+1)},
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Normalize(input); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Normalize(%+v) = %v, want ErrInvalid", input, err)
			}
		})
	}
}
