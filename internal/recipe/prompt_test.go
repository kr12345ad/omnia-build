package recipe

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecipeSystemPromptExactAndStable(t *testing.T) {
	created := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	r := Recipe{
		ID:              "rcp_stable",
		Name:            "Focused Fixes",
		NameSource:      NameSourceAuto,
		CreatedAt:       created,
		UpdatedAt:       created.Add(time.Hour),
		Project:         Project{Directory: "/work/acme", Worktree: "/work/acme-wt"},
		Mode:            "default",
		Agent:           "build",
		Model:           Model{ProviderID: "openai", ModelID: "gpt-5", Variant: "high"},
		Permissions:     Permissions{AutoApprove: true, Scopes: []string{"write", "read"}},
		Skills:          []string{"zeta", "alpha"},
		Layout:          Layout{Panels: []string{"terminal", "chat"}, Sidebar: "files", Focus: "chat"},
		PinnedContext:   []string{"README.md", "AGENTS.md"},
		Persona:         "- Prefers concise responses.",
		Habits:          "- Runs tests via go test.",
		Conventions:     "- Primary language: Go.",
		Notes:           "Capture evidence: prompts=1, files=0, changedFiles=0, projectFiles=0, commands=0, commits=0.",
		Attachment:      "Runbook: docs/runbook.md",
		Source:          SourceAuto,
		Frozen:          true,
		SourceSessionID: "sess-9",
	}
	const want = `## Workspace Recipe: Focused Fixes

Apply this saved workspace recipe unless the user asks otherwise.

Project: /work/acme
Worktree: /work/acme-wt
Mode: default
Agent: build
Model: openai/gpt-5 (variant: high)
Permissions: auto-approve
Scopes: read, write
Skills: alpha, zeta
Layout: panels: chat, terminal; sidebar: files; focus: chat

Pinned context:
- AGENTS.md
- README.md

Persona:
- Prefers concise responses.

Habits:
- Runs tests via go test.

Conventions:
- Primary language: Go.

Notes:
Capture evidence: prompts=1, files=0, changedFiles=0, projectFiles=0, commands=0, commits=0.

Attachment:
Runbook: docs/runbook.md
`
	first := RecipeSystemPrompt(&r)
	if first != want {
		t.Fatalf("RecipeSystemPrompt mismatch:\n--- got ---\n%s\n--- want ---\n%s", first, want)
	}
	for range 5 {
		if got := RecipeSystemPrompt(&r); got != first {
			t.Fatalf("RecipeSystemPrompt not stable across calls:\n%s", got)
		}
	}

	// Slice order and volatile bookkeeping fields do not affect the block.
	reordered := cloneRecipe(r)
	slices.Reverse(reordered.Permissions.Scopes)
	slices.Reverse(reordered.Skills)
	slices.Reverse(reordered.Layout.Panels)
	slices.Reverse(reordered.PinnedContext)
	reordered.ID = "rcp_other"
	reordered.NameSource = NameSourceUser
	reordered.CreatedAt = created.Add(-48 * time.Hour)
	reordered.UpdatedAt = created.Add(48 * time.Hour)
	reordered.Source = SourceImported
	reordered.Frozen = false
	reordered.SourceSessionID = "sess-other"
	if got := RecipeSystemPrompt(&reordered); got != want {
		t.Fatalf("RecipeSystemPrompt changed with order/volatile fields:\n%s", got)
	}

	// Mutating the input slices through the prompt path must not mutate r.
	if !slices.Equal(r.Skills, []string{"zeta", "alpha"}) {
		t.Errorf("RecipeSystemPrompt mutated input skills: %v", r.Skills)
	}
}

func TestRecipeSystemPromptMinimalAndOptionalFields(t *testing.T) {
	if got := RecipeSystemPrompt(nil); got != "" {
		t.Fatalf("RecipeSystemPrompt(nil) = %q, want empty", got)
	}
	const header = "## Workspace Recipe: %s\n\nApply this saved workspace recipe unless the user asks otherwise.\n"
	if got := RecipeSystemPrompt(&Recipe{}); got != "## Workspace Recipe: Untitled Recipe\n\nApply this saved workspace recipe unless the user asks otherwise.\n" {
		t.Errorf("empty recipe prompt = %q", got)
	}
	if got := RecipeSystemPrompt(&Recipe{Name: "  "}); got != "## Workspace Recipe: Untitled Recipe\n\nApply this saved workspace recipe unless the user asks otherwise.\n" {
		t.Errorf("blank-name recipe prompt = %q", got)
	}

	cases := map[string]struct {
		recipe Recipe
		want   string
	}{
		"model only": {
			recipe: Recipe{Name: "M", Model: Model{ModelID: "gpt-5"}},
			want:   "Model: gpt-5",
		},
		"provider only": {
			recipe: Recipe{Name: "M", Model: Model{ProviderID: "openai"}},
			want:   "Model: openai",
		},
		"variant only omitted": {
			recipe: Recipe{Name: "M", Model: Model{Variant: "high"}},
			want:   "",
		},
		"scopes only": {
			recipe: Recipe{Name: "M", Permissions: Permissions{Scopes: []string{"bash"}}},
			want:   "Scopes: bash",
		},
		"layout focus only": {
			recipe: Recipe{Name: "M", Layout: Layout{Focus: "chat"}},
			want:   "Layout: focus: chat",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := RecipeSystemPrompt(&tc.recipe)
			if tc.want == "" {
				if containsLine(got, "Model:") || containsLine(got, "Scopes:") || containsLine(got, "Permissions:") {
					t.Errorf("unexpected optional line in %q", got)
				}
				return
			}
			if !containsLine(got, tc.want) {
				t.Errorf("prompt = %q, want line %q", got, tc.want)
			}
		})
	}

	// Only the header block is emitted when there is nothing else to say.
	if got := RecipeSystemPrompt(&Recipe{Name: "Bare"}); got != fmt.Sprintf(header, "Bare") {
		t.Errorf("bare prompt = %q", got)
	}
}

func containsLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\n"), line)
}
