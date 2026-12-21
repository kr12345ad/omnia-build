package command

import (
	"slices"
	"testing"
)

func TestMatchingCompletesSubcommandsByLevel(t *testing.T) {
	r := &Registry{}
	for query, want := range map[string][]string{
		"/flow ":               {"flow list", "flow show", "flow run", "flow stop", "flow new", "flow from-skill", "flow edit", "flow inspect"},
		"/flow sh":             {"flow show"},
		"/plugin marketplace ": {"plugin marketplace list", "plugin marketplace add", "plugin marketplace remove", "plugin marketplace sync"},
		"/marketplace ":        {"marketplace list", "marketplace search", "marketplace installed", "marketplace install", "marketplace info", "marketplace test", "marketplace remove"},
		"/marketplace inst":    {"marketplace installed", "marketplace install"},
		"/pair ":               {"pair create", "pair join", "pair status", "pair cancel", "pair leave", "pair unpair"},
		"/pair j":              {"pair join"},
		"/memory edit g":       {"memory edit global"},
		"/import ":             {"import opencode", "import codex", "import claude", "import all"},
		"/import cl":           {"import claude"},
		"/flow show ":          nil,
	} {
		var got []string
		for _, info := range r.Matching(query) {
			got = append(got, info.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("Matching(%q) = %v, want %v", query, got, want)
		}
	}
}
