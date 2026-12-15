package recipe

import (
	"fmt"
	pathpkg "path"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var (
	reConcise      = regexp.MustCompile(`(?i)\b(concise(ly)?|brief(ly)?|short|terse)\b`)
	reDetailed     = regexp.MustCompile(`(?i)\b(detailed|thorough|in[- ]depth|comprehensive)\b`)
	reExplain      = regexp.MustCompile(`(?i)\b(explain|walk me through)\b`)
	reStep         = regexp.MustCompile(`(?i)\b(step[- ]by[- ]step|walk me through)\b`)
	rePlan         = regexp.MustCompile(`(?i)\b(plan first|plan before|propose a plan|make a plan|outline)\b`)
	reAsk          = regexp.MustCompile(`(?i)\b(ask (me )?(before|first|questions?)|clarify(ing)? questions?)\b`)
	reMinimal      = regexp.MustCompile(`(?i)\b(minimal (diff|changes?)|small (diff|changes?)|focused (diff|changes?)|surgical|(diff|changes?) (is |be |stay )?(minimal|small|focused))\b`)
	reNoDeps       = regexp.MustCompile(`(?i)\b(no new dependencies|no (added )?dependencies|without (adding |new )?dependencies|avoid (new )?dependencies|zero dependencies)\b`)
	reNoComments   = regexp.MustCompile(`(?i)\b(no comments|minimal comments|without comments|avoid comments)\b`)
	reDocs         = regexp.MustCompile(`(?i)\b(document|documentation|docstrings?|comments?)\b`)
	reConventional = regexp.MustCompile(`^[a-z]+(\([^)]*\))?!?: \S`)
	reTicket       = regexp.MustCompile(`^\[?[A-Z][A-Z0-9]+-[0-9]+\]?[: ]`)
	reJSTestFile   = regexp.MustCompile(`^.+\.(test|spec)\.[cm]?[jt]sx?$`)
)

var intentRules = []struct {
	pattern *regexp.Regexp
	line    string
}{
	{regexp.MustCompile(`(?i)\b(fix|fixes|bug|bugs|debug|broken|error|errors|issue|issues)\b`), "Typically fixes bugs and debugs issues."},
	{regexp.MustCompile(`(?i)\b(test|tests|testing|tdd|coverage)\b`), "Focuses on testing and verification."},
	{regexp.MustCompile(`(?i)\b(review|audit|inspect|critique)\b`), "Frequently reviews code and changes."},
	{regexp.MustCompile(`(?i)\b(refactor|cleanup|clean up|simplify|rename|restructure)\b`), "Frequently refactors and simplifies code."},
	{regexp.MustCompile(`(?i)\b(document|docs|documentation|readme|changelog)\b`), "Writes and updates documentation."},
	{regexp.MustCompile(`(?i)\b(explain|understand|walk me through)\b`), "Explains code and concepts."},
	{regexp.MustCompile(`(?i)\b(implement|build|add|create|feature|features|develop)\b`), "Typically implements features and changes."},
}

var languageByExt = map[string]string{
	".go":    "Go",
	".ts":    "TypeScript",
	".tsx":   "TypeScript",
	".js":    "JavaScript",
	".jsx":   "JavaScript",
	".mjs":   "JavaScript",
	".cjs":   "JavaScript",
	".py":    "Python",
	".rs":    "Rust",
	".rb":    "Ruby",
	".java":  "Java",
	".kt":    "Kotlin",
	".swift": "Swift",
	".c":     "C",
	".h":     "C",
	".cc":    "C++",
	".cpp":   "C++",
	".hpp":   "C++",
	".cs":    "C#",
	".php":   "PHP",
	".sh":    "Shell",
	".bash":  "Shell",
	".zsh":   "Shell",
	".sql":   "SQL",
}

var manifestRules = []struct {
	file string
	line string
}{
	{"go.mod", "Uses Go modules (go.mod)."},
	{"go.work", "Uses a Go workspace (go.work)."},
	{"package.json", "Uses a Node package (package.json)."},
	{"Cargo.toml", "Uses a Rust crate (Cargo.toml)."},
	{"pyproject.toml", "Uses Python packaging (pyproject.toml)."},
	{"Makefile", "Uses Make for project tasks (Makefile)."},
}

var pinnedPriority = []string{
	"AGENTS.md",
	"README.md",
	"go.mod",
	"package.json",
	"pyproject.toml",
	"Cargo.toml",
	"Makefile",
}

// Empty reports whether the evidence carries nothing to learn from.
func (ev Evidence) Empty() bool {
	nonEmpty := func(items []string) bool {
		for _, item := range items {
			if strings.TrimSpace(item) != "" {
				return true
			}
		}
		return false
	}
	if nonEmpty(ev.Prompts) || nonEmpty(ev.Files) || nonEmpty(ev.ChangedFiles) || nonEmpty(ev.ProjectFiles) ||
		nonEmpty(ev.Commands) || nonEmpty(ev.Commits) || nonEmpty(ev.Scopes) {
		return false
	}
	if ev.AutoApprove || ev.Terminal || ev.LocalOnly {
		return false
	}
	return collapseSpace(ev.Agent, 0) == "" && collapseSpace(ev.Mode, 0) == "" && collapseSpace(ev.ProjectName, 0) == ""
}

type preparedEvidence struct {
	prompts     []string
	files       []string
	changed     []string
	project     []string
	allFiles    []string
	commands    []string
	commits     []string
	scopes      []string
	agent       string
	mode        string
	projectName string
}

func prepareEvidence(ev Evidence) preparedEvidence {
	pe := preparedEvidence{
		files:       cleanEvidencePaths(ev.Files),
		changed:     cleanEvidencePaths(ev.ChangedFiles),
		project:     cleanEvidencePaths(ev.ProjectFiles),
		commands:    cleanEvidenceStrings(ev.Commands, 512),
		commits:     cleanEvidenceStrings(ev.Commits, 300),
		scopes:      cleanEvidenceStrings(ev.Scopes, MaxScopeLen),
		agent:       collapseSpace(ev.Agent, MaxAgentLen),
		mode:        collapseSpace(ev.Mode, MaxModeLen),
		projectName: collapseSpace(ev.ProjectName, 80),
	}
	for _, prompt := range ev.Prompts {
		if p := collapseSpace(prompt, 4000); p != "" {
			pe.prompts = append(pe.prompts, p)
		}
	}
	seen := make(map[string]bool, len(pe.files)+len(pe.changed)+len(pe.project))
	for _, list := range [][]string{pe.files, pe.changed, pe.project} {
		for _, p := range list {
			if !seen[p] {
				seen[p] = true
				pe.allFiles = append(pe.allFiles, p)
			}
		}
	}
	slices.Sort(pe.allFiles)
	return pe
}

func cleanEvidencePaths(items []string) []string {
	var out []string
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		p := singleLine(item, MaxProjectPathLen)
		p = strings.ReplaceAll(p, `\`, "/")
		for strings.HasPrefix(p, "./") {
			p = p[2:]
		}
		p = strings.TrimSuffix(p, "/")
		if p == "" || p == "." || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func cleanEvidenceStrings(items []string, maxRunes int) []string {
	var out []string
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		v := collapseSpace(item, maxRunes)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// BuildProfile derives a deterministic working profile from evidence without
// calling a model. Derived statements are fixed phrases selected from the
// evidence: raw prompt text is never echoed into the profile. Equivalent
// evidence in a different order produces the same Profile.
func BuildProfile(ev Evidence) Profile {
	if ev.Empty() {
		return Profile{}
	}
	pe := prepareEvidence(ev)
	var persona []string
	var habits []string
	var conventions []string

	if pe.projectName != "" {
		persona = append(persona, fmt.Sprintf("Works in the %s project.", pe.projectName))
	}
	if line := dominantIntent(pe.prompts); line != "" {
		persona = append(persona, line)
	}
	joinedPrompts := strings.Join(pe.prompts, "\n")
	switch {
	case reConcise.MatchString(joinedPrompts):
		persona = append(persona, "Prefers concise responses.")
	case reDetailed.MatchString(joinedPrompts) || reExplain.MatchString(joinedPrompts):
		persona = append(persona, "Prefers detailed explanations.")
	}
	if reStep.MatchString(joinedPrompts) {
		persona = append(persona, "Likes step-by-step walkthroughs.")
	}
	if rePlan.MatchString(joinedPrompts) {
		persona = append(persona, "Plans before making changes.")
	}
	if reAsk.MatchString(joinedPrompts) {
		persona = append(persona, "Asks clarifying questions before acting.")
	}
	if reMinimal.MatchString(joinedPrompts) {
		persona = append(persona, "Keeps changes focused and minimal.")
	}
	if reNoDeps.MatchString(joinedPrompts) {
		persona = append(persona, "Avoids adding new dependencies.")
	}
	if reNoComments.MatchString(joinedPrompts) {
		persona = append(persona, "Prefers minimal code comments.")
	} else if reDocs.MatchString(joinedPrompts) {
		persona = append(persona, "Values clear code documentation.")
	}

	if pe.mode != "" {
		habits = append(habits, fmt.Sprintf("Works in %s mode.", pe.mode))
	}
	if pe.agent != "" {
		habits = append(habits, fmt.Sprintf("Uses the %s agent.", pe.agent))
	}
	if ev.Terminal || len(pe.commands) > 0 {
		habits = append(habits, "Prefers terminal-driven workflows.")
	}
	habits = append(habits, commandHabits(pe.commands)...)
	if ev.AutoApprove {
		habits = append(habits, "Runs with auto-approve enabled.")
	}
	if ev.LocalOnly {
		habits = append(habits, "Stays local; avoids remote services unless asked.")
	}
	if len(pe.scopes) > 0 {
		shown := pe.scopes
		if len(shown) > 8 {
			shown = shown[:8]
		}
		habits = append(habits, fmt.Sprintf("Common permission scopes: %s.", strings.Join(shown, ", ")))
	}

	conventions = append(conventions, conventionLines(pe)...)

	profile := Profile{
		Persona:     strings.Join(persona, "\n"),
		Habits:      strings.Join(habits, "\n"),
		Conventions: strings.Join(conventions, "\n"),
		Notes: fmt.Sprintf("Capture evidence: prompts=%d, files=%d, changedFiles=%d, projectFiles=%d, commands=%d, commits=%d.",
			len(pe.prompts), len(pe.files), len(pe.changed), len(pe.project), len(pe.commands), len(pe.commits)),
		PinnedContext: pinnedContext(pe.project),
		Scopes:        slices.Clone(pe.scopes),
	}
	return profile
}

func dominantIntent(prompts []string) string {
	best, bestCount := "", 0
	for _, rule := range intentRules {
		count := 0
		for _, prompt := range prompts {
			if rule.pattern.MatchString(prompt) {
				count++
			}
		}
		if count > bestCount {
			best, bestCount = rule.line, count
		}
	}
	return best
}

// Apply copies the profile's derived fields onto r: Persona, Habits,
// Conventions, Notes, PinnedContext and Permissions.Scopes.
func (p Profile) Apply(r *Recipe) {
	if r == nil {
		return
	}
	r.Persona = p.Persona
	r.Habits = p.Habits
	r.Conventions = p.Conventions
	r.Notes = p.Notes
	r.PinnedContext = slices.Clone(p.PinnedContext)
	r.Permissions.Scopes = slices.Clone(p.Scopes)
}

func conventionLines(pe preparedEvidence) []string {
	var lines []string

	langs := primaryLanguages(pe)
	switch len(langs) {
	case 0:
	case 1:
		lines = append(lines, fmt.Sprintf("Primary language: %s.", langs[0]))
	default:
		lines = append(lines, fmt.Sprintf("Primary languages: %s.", strings.Join(langs, ", ")))
	}

	hasRoot := func(name string) bool { return slices.Contains(pe.project, name) }
	hasBase := func(name string) bool {
		for _, p := range pe.allFiles {
			if p == name || strings.HasSuffix(p, "/"+name) {
				return true
			}
		}
		return false
	}
	if hasRoot("AGENTS.md") || hasBase("AGENTS.md") {
		lines = append(lines, "Follow repository instructions in AGENTS.md.")
	}
	if hasRoot("README.md") || hasBase("README.md") {
		lines = append(lines, "Keep README.md in sync with behavior.")
	}
	for _, rule := range manifestRules {
		if hasBase(rule.file) {
			lines = append(lines, rule.line)
		}
	}

	goTests, jsTests, pyTests := false, false, false
	for _, p := range pe.allFiles {
		base := pathpkg.Base(p)
		lower := strings.ToLower(base)
		switch {
		case strings.HasSuffix(lower, "_test.go"):
			goTests = true
		case strings.HasPrefix(lower, "test_") && strings.HasSuffix(lower, ".py"),
			strings.HasSuffix(lower, "_test.py"):
			pyTests = true
		case reJSTestFile.MatchString(lower):
			jsTests = true
		}
	}
	if goTests {
		lines = append(lines, "Tests use Go *_test.go files.")
	}
	if jsTests {
		lines = append(lines, "Tests use *.test.* or *.spec.* files.")
	}
	if pyTests {
		lines = append(lines, "Tests use test_*.py files.")
	}

	if len(pe.commits) > 0 {
		conventional, tickets := 0, 0
		for _, commit := range pe.commits {
			if reConventional.MatchString(commit) {
				conventional++
			}
			if reTicket.MatchString(commit) {
				tickets++
			}
		}
		threshold := func(count, total int) bool { return count*5 >= total*3 }
		if threshold(conventional, len(pe.commits)) {
			lines = append(lines, "Commits follow Conventional Commits.")
		}
		if threshold(tickets, len(pe.commits)) {
			lines = append(lines, "Commit messages reference tracker tickets.")
		}
	}
	return lines
}

func primaryLanguages(pe preparedEvidence) []string {
	counts := make(map[string]int)
	for _, p := range pe.allFiles {
		if lang, ok := languageByExt[strings.ToLower(pathpkg.Ext(p))]; ok {
			counts[lang]++
		}
	}
	if len(counts) == 0 {
		hasBase := func(name string) bool {
			for _, p := range pe.allFiles {
				if p == name || strings.HasSuffix(p, "/"+name) {
					return true
				}
			}
			return false
		}
		for _, fallback := range []struct{ file, lang string }{
			{"go.mod", "Go"},
			{"Cargo.toml", "Rust"},
			{"pyproject.toml", "Python"},
		} {
			if hasBase(fallback.file) {
				return []string{fallback.lang}
			}
		}
		return nil
	}
	type langCount struct {
		lang  string
		count int
	}
	ranked := make([]langCount, 0, len(counts))
	for lang, count := range counts {
		ranked = append(ranked, langCount{lang, count})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		return ranked[i].lang < ranked[j].lang
	})
	limit := min(3, len(ranked))
	out := make([]string, 0, limit)
	for _, item := range ranked[:limit] {
		out = append(out, item.lang)
	}
	return out
}

func pinnedContext(projectFiles []string) []string {
	var out []string
	for _, want := range pinnedPriority {
		if len(out) >= 5 {
			break
		}
		if slices.Contains(projectFiles, want) {
			out = append(out, want)
		}
	}
	return out
}

func commandHabits(commands []string) []string {
	if len(commands) == 0 {
		return nil
	}
	var tests, lint, build []string
	var gitCheck, ghPR bool
	testSet, lintSet, buildSet := map[string]bool{}, map[string]bool{}, map[string]bool{}
	add := func(set map[string]bool, list *[]string, label string) {
		if !set[label] {
			set[label] = true
			*list = append(*list, label)
		}
	}
	for _, command := range commands {
		tokens := shellTokens(command)
		if hasPair(tokens, "go", "test") || hasToken(tokens, "gotestsum") {
			add(testSet, &tests, "go test")
		} else if hasToken(tokens, "pytest") || hasToken(tokens, "py.test") {
			add(testSet, &tests, "pytest")
		} else if hasPair(tokens, "npm", "test") || hasTriple(tokens, "npm", "run", "test") {
			add(testSet, &tests, "npm test")
		} else if hasPair(tokens, "pnpm", "test") || hasTriple(tokens, "pnpm", "run", "test") {
			add(testSet, &tests, "pnpm test")
		} else if hasPair(tokens, "yarn", "test") || hasTriple(tokens, "yarn", "run", "test") {
			add(testSet, &tests, "yarn test")
		} else if hasPair(tokens, "cargo", "test") {
			add(testSet, &tests, "cargo test")
		} else if hasPair(tokens, "make", "test") {
			add(testSet, &tests, "make test")
		} else if hasToken(tokens, "jest") {
			add(testSet, &tests, "jest")
		} else if hasToken(tokens, "vitest") {
			add(testSet, &tests, "vitest")
		}
		if hasPair(tokens, "go", "vet") {
			add(lintSet, &lint, "go vet")
		} else if hasToken(tokens, "gofmt") || hasPair(tokens, "go", "fmt") {
			add(lintSet, &lint, "gofmt")
		} else if hasToken(tokens, "golangci-lint") {
			add(lintSet, &lint, "golangci-lint")
		} else if hasPair(tokens, "cargo", "clippy") {
			add(lintSet, &lint, "cargo clippy")
		} else if hasToken(tokens, "eslint") {
			add(lintSet, &lint, "eslint")
		} else if hasToken(tokens, "prettier") {
			add(lintSet, &lint, "prettier")
		} else if hasToken(tokens, "ruff") {
			add(lintSet, &lint, "ruff")
		} else if hasToken(tokens, "black") {
			add(lintSet, &lint, "black")
		} else if hasTriple(tokens, "npm", "run", "lint") {
			add(lintSet, &lint, "npm run lint")
		} else if hasPair(tokens, "pnpm", "lint") {
			add(lintSet, &lint, "pnpm lint")
		} else if hasPair(tokens, "yarn", "lint") {
			add(lintSet, &lint, "yarn lint")
		} else if hasPair(tokens, "make", "lint") {
			add(lintSet, &lint, "make lint")
		}
		if hasPair(tokens, "go", "build") {
			add(buildSet, &build, "go build")
		} else if hasPair(tokens, "cargo", "build") {
			add(buildSet, &build, "cargo build")
		} else if hasTriple(tokens, "npm", "run", "build") {
			add(buildSet, &build, "npm run build")
		} else if hasPair(tokens, "pnpm", "build") {
			add(buildSet, &build, "pnpm build")
		} else if hasPair(tokens, "yarn", "build") {
			add(buildSet, &build, "yarn build")
		}
		if hasPair(tokens, "git", "status") || hasPair(tokens, "git", "diff") || hasPair(tokens, "git", "log") {
			gitCheck = true
		}
		if hasPair(tokens, "gh", "pr") {
			ghPR = true
		}
	}
	slices.Sort(tests)
	slices.Sort(lint)
	slices.Sort(build)
	var lines []string
	if len(tests) > 0 {
		lines = append(lines, "Runs tests via "+humanJoin(tests)+".")
	}
	if len(lint) > 0 {
		lines = append(lines, "Runs lint/format via "+humanJoin(lint)+".")
	}
	if len(build) > 0 {
		lines = append(lines, "Builds via "+humanJoin(build)+".")
	}
	if gitCheck {
		lines = append(lines, "Checks git status and diffs while working.")
	}
	if ghPR {
		lines = append(lines, "Uses gh for pull requests.")
	}
	return lines
}

func shellTokens(command string) []string {
	fields := strings.Fields(strings.ToLower(command))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		token := strings.Trim(field, ";&|()\"'`")
		if token != "" {
			out = append(out, token)
		}
	}
	return out
}

func hasToken(tokens []string, want string) bool {
	return slices.Contains(tokens, want)
}

func hasPair(tokens []string, a, b string) bool {
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] == a && tokens[i+1] == b {
			return true
		}
	}
	return false
}

func hasTriple(tokens []string, a, b, c string) bool {
	for i := 0; i+2 < len(tokens); i++ {
		if tokens[i] == a && tokens[i+1] == b && tokens[i+2] == c {
			return true
		}
	}
	return false
}

func humanJoin(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
	}
}

// RecipeSystemPrompt renders the stable system-prompt block for a recipe. It
// depends only on the recipe's name, workspace settings and profile text: IDs,
// timestamps, provenance and frozen state are omitted, and slice fields are
// sorted so equivalent recipes produce identical blocks. A nil recipe yields
// the empty string.
func RecipeSystemPrompt(r *Recipe) string {
	if r == nil {
		return ""
	}
	name := collapseSpace(r.Name, MaxNameLen)
	if name == "" {
		name = "Untitled Recipe"
	}
	var blocks []string
	blocks = append(blocks, fmt.Sprintf("## Workspace Recipe: %s\n\nApply this saved workspace recipe unless the user asks otherwise.", name))

	var facts []string
	if dir := singleLine(r.Project.Directory, MaxProjectPathLen); dir != "" {
		facts = append(facts, "Project: "+dir)
	}
	if wt := singleLine(r.Project.Worktree, MaxProjectPathLen); wt != "" {
		facts = append(facts, "Worktree: "+wt)
	}
	if mode := collapseSpace(r.Mode, MaxModeLen); mode != "" {
		facts = append(facts, "Mode: "+mode)
	}
	if agent := collapseSpace(r.Agent, MaxAgentLen); agent != "" {
		facts = append(facts, "Agent: "+agent)
	}
	if model := modelLabel(r.Model); model != "" {
		facts = append(facts, "Model: "+model)
	}
	if r.Permissions.AutoApprove {
		facts = append(facts, "Permissions: auto-approve")
	}
	if scopes := sortedUnique(r.Permissions.Scopes); len(scopes) > 0 {
		facts = append(facts, "Scopes: "+strings.Join(scopes, ", "))
	}
	if skills := sortedUnique(r.Skills); len(skills) > 0 {
		facts = append(facts, "Skills: "+strings.Join(skills, ", "))
	}
	if layout := layoutLabel(r.Layout); layout != "" {
		facts = append(facts, "Layout: "+layout)
	}
	if len(facts) > 0 {
		blocks = append(blocks, strings.Join(facts, "\n"))
	}

	if pinned := sortedUnique(r.PinnedContext); len(pinned) > 0 {
		var b strings.Builder
		b.WriteString("Pinned context:")
		for _, item := range pinned {
			b.WriteString("\n- ")
			b.WriteString(item)
		}
		blocks = append(blocks, b.String())
	}
	for _, section := range []struct {
		title string
		text  string
	}{
		{"Persona", r.Persona},
		{"Habits", r.Habits},
		{"Conventions", r.Conventions},
		{"Notes", r.Notes},
		{"Attachment", r.Attachment},
	} {
		if text := strings.TrimSpace(section.text); text != "" {
			blocks = append(blocks, section.title+":\n"+text)
		}
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

func modelLabel(m Model) string {
	provider := collapseSpace(m.ProviderID, MaxProviderIDLen)
	model := collapseSpace(m.ModelID, MaxModelIDLen)
	variant := collapseSpace(m.Variant, MaxVariantLen)
	var label string
	switch {
	case provider != "" && model != "":
		label = provider + "/" + model
	case model != "":
		label = model
	case provider != "":
		label = provider
	default:
		return ""
	}
	if variant != "" {
		label += " (variant: " + variant + ")"
	}
	return label
}

func layoutLabel(l Layout) string {
	var parts []string
	if panels := sortedUnique(l.Panels); len(panels) > 0 {
		parts = append(parts, "panels: "+strings.Join(panels, ", "))
	}
	if sidebar := collapseSpace(l.Sidebar, MaxLayoutLabelLen); sidebar != "" {
		parts = append(parts, "sidebar: "+sidebar)
	}
	if focus := collapseSpace(l.Focus, MaxLayoutLabelLen); focus != "" {
		parts = append(parts, "focus: "+focus)
	}
	return strings.Join(parts, "; ")
}
