package importcompat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
)

// SourceFromString accepts the source names used by the CLI and /import.
func SourceFromString(raw string) (Source, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "opencode", "open-code":
		return SourceOpenCode, nil
	case "codex", "codex-cli":
		return SourceCodex, nil
	case "claude", "claude-code", "claudecode":
		return SourceClaude, nil
	case "all", "":
		return SourceAll, nil
	default:
		return "", fmt.Errorf("unknown import source %q (want opencode, codex, claude, or all)", raw)
	}
}

// ScopeFromString accepts project, user, or both (default).
func ScopeFromString(raw string) (Scope, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "both", "all":
		return ScopeBoth, nil
	case "project", "repo":
		return ScopeProject, nil
	case "user", "global":
		return ScopeUser, nil
	default:
		return "", fmt.Errorf("unknown scope %q (want project, user, or both)", raw)
	}
}

func (o Options) hasProject() bool { return o.Scope != ScopeUser }
func (o Options) hasUser() bool    { return o.Scope != ScopeProject }

// PlanImport scans the selected source(s) and returns a migration plan without
// writing anything. Call Plan.Apply to write files.
func PlanImport(opts Options) (*Plan, error) {
	resolved, err := resolveOptions(opts)
	if err != nil {
		return nil, err
	}
	if resolved.Source != SourceOpenCode && resolved.Source != SourceCodex && resolved.Source != SourceClaude && resolved.Source != SourceAll {
		return nil, fmt.Errorf("unknown import source %q", resolved.Source)
	}
	p := newPlanner(resolved)
	sources := []Source{resolved.Source}
	if resolved.Source == SourceAll {
		// Deterministic order; the first source's conflicting file wins because
		// later sources skip existing destinations unless Force is set.
		sources = []Source{SourceClaude, SourceCodex, SourceOpenCode}
	}
	for _, source := range sources {
		switch source {
		case SourceClaude:
			planClaude(p)
		case SourceCodex:
			planCodex(p)
		case SourceOpenCode:
			planOpenCode(p)
		}
	}
	if resolved.Sessions {
		planSessionsForSources(p, sources)
	}
	return p.plan, nil
}

// --- markdown/frontmatter conversion helpers ---

func normalizeAgentMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default", "normal":
		return "default"
	case "explore", "plan", "readonly", "read-only":
		return "explore"
	case "edit", "acceptedits", "accept-edits", "accept_edits":
		return "acceptEdits"
	case "bypass", "bypasspermissions", "bypass-permissions", "yolo":
		return "bypassPermissions"
	case "dontask", "dont-ask", "dont_ask":
		return "dontAsk"
	case "auto":
		return "auto"
	default:
		return strings.TrimSpace(raw)
	}
}

type sanitizedAgentFrontmatter struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description,omitempty"`
	Color       string   `yaml:"color,omitempty"`
	WhenToUse   string   `yaml:"when-to-use,omitempty"`
	Model       string   `yaml:"model,omitempty"`
	Mode        string   `yaml:"mode,omitempty"`
	AllowTools  []string `yaml:"allow_tools,omitempty"`
	DenyTools   []string `yaml:"deny_tools,omitempty"`
	Skills      []string `yaml:"skills,omitempty"`
	McpServers  []string `yaml:"mcp-servers,omitempty"`
	MaxSteps    int      `yaml:"max-steps,omitempty"`
}

func renderAgentFile(front sanitizedAgentFrontmatter, body string) []byte {
	if front.Name == "" {
		front.Name = "agent"
	}
	if strings.TrimSpace(front.Mode) == "" {
		front.Mode = "default"
	}
	return renderFrontmatterDoc(front, body)
}

type sanitizedCommandFrontmatter struct {
	Name         string `yaml:"name"`
	Description  string `yaml:"description,omitempty"`
	Namespace    string `yaml:"namespace,omitempty"`
	ArgumentHint string `yaml:"argument-hint,omitempty"`
}

func renderCommandFile(name, description, namespace, argumentHint, body string) []byte {
	if name == "" {
		name = "command"
	}
	return renderFrontmatterDoc(sanitizedCommandFrontmatter{
		Name:         name,
		Description:  strings.TrimSpace(description),
		Namespace:    strings.TrimSpace(namespace),
		ArgumentHint: strings.TrimSpace(argumentHint),
	}, body)
}

func splitCommandPath(rel string) (name, namespace string) {
	rel = strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))
	parts := strings.Split(rel, "/")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if s := sanitizeName(part); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return "command", ""
	}
	name = cleaned[len(cleaned)-1]
	if len(cleaned) > 1 {
		namespace = strings.Join(cleaned[:len(cleaned)-1], "-")
	}
	return name, namespace
}

type sanitizedSkillFrontmatter struct {
	Name         string   `yaml:"name"`
	Description  string   `yaml:"description,omitempty"`
	Namespace    string   `yaml:"namespace,omitempty"`
	AllowedTools []string `yaml:"allowed-tools,omitempty"`
	ArgumentHint string   `yaml:"argument-hint,omitempty"`
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func transformSkillMarkdown(id string, data []byte) []byte {
	fields, body, err := parseFrontmatter(data)
	if err != nil {
		// A malformed frontmatter source should not lose the body.
		fields = map[string]any{}
		body = string(data)
	}
	display := stringField(fields, "name")
	sanID := slugPattern.FindString(display)
	if sanID == "" {
		sanID = sanitizeName(id)
	}
	if sanID == "" {
		sanID = "skill"
	}
	description := stringField(fields, "description", "when_to_use", "when-to-use")
	argumentHint := stringField(fields, "argument-hint", "argument_hint")
	allowed := stringList(fields["allowed-tools"], true)
	if len(allowed) == 0 {
		allowed = stringList(fields["allowed_tools"], true)
	}
	front := sanitizedSkillFrontmatter{
		Name:         sanID,
		Description:  description,
		AllowedTools: allowed,
		ArgumentHint: argumentHint,
	}
	if body == "" {
		body = string(data)
	}
	return renderFrontmatterDoc(front, body)
}

func writeTreeSkill(p *planner, origin, srcDir, destRoot, fallbackID string) {
	id := sanitizeName(filepath.Base(srcDir))
	if id == "" {
		id = sanitizeName(fallbackID)
	}
	if id == "" {
		id = "skill"
	}
	destDir := filepath.Join(destRoot, "skills", id)
	files, err := collectTreeFiles(srcDir)
	if err != nil {
		p.warn("skipped skill %s: %v", srcDir, err)
		return
	}
	if len(files) == 0 {
		return
	}
	p.addTree(origin, srcDir, destDir, kindSkill, func(rel string, data []byte) ([]byte, error) {
		if strings.EqualFold(rel, "SKILL.md") {
			return transformSkillMarkdown(id, data), nil
		}
		return data, nil
	})
}

func writeFlatSkill(p *planner, origin, srcFile, destRoot, id string) {
	data, err := osReadFile(srcFile)
	if err != nil {
		p.warn("skipped skill %s: %v", srcFile, err)
		return
	}
	if id = sanitizeName(id); id == "" {
		id = "skill"
	}
	transformed := transformSkillMarkdown(id, data)
	destDir := filepath.Join(destRoot, "skills", id)
	// Match addTree's transactional behavior: skip if any existing file in
	// the destination differs and Force is false.
	dest := filepath.Join(destDir, "SKILL.md")
	if existing, exists, err := p.readProjected(dest); err == nil && exists && !bytes.Equal(existing, transformed) && !p.opts.Force {
		p.warn("skipped %s: skill already exists (use --force to overwrite)", dest)
		return
	}
	if p.addFile(origin, dest, transformed, defaultWritePerm, kindSkill, 1) {
		return
	}
}

func writeCommandFile(p *planner, origin, destRoot, name, namespace, description, hint string, body []byte) {
	name = sanitizeName(name)
	if name == "" {
		return
	}
	if namespace != "" {
		namespace = sanitizeName(namespace)
	}
	fileName := name
	if namespace != "" {
		// Keep namespaced commands in distinct files; the registry scans only
		// the top level of commands/ and derives identity from frontmatter.
		fileName = namespace + "-" + name
	}
	path := filepath.Join(destRoot, "commands", fileName+".md")
	p.addFile(origin, path, renderCommandFile(name, description, namespace, hint, strings.TrimSpace(string(body))), defaultWritePerm, kindCommand, 1)
}

func writeListedCommands(p *planner, origin, srcDir, destRoot string) {
	if !existingDir(srcDir) {
		return
	}
	err := filepath.WalkDir(srcDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return nil
		}
		data, err := osReadFile(path)
		if err != nil {
			return nil
		}
		fields, body, err := parseFrontmatter(data)
		if err != nil {
			p.warn("skipped command %s: %v", path, err)
			return nil
		}
		name, namespace := splitCommandPath(rel)
		if n := sanitizeName(stringField(fields, "name")); n != "" {
			name = n
		}
		if ns := sanitizeName(stringField(fields, "namespace")); ns != "" {
			namespace = ns
		}
		description := stringField(fields, "description")
		hint := rawFrontmatterString(data, "argument-hint", "argument_hint")
		if hint == "" {
			hint = stringField(fields, "argument-hint", "argument_hint")
		}
		if origin == "opencode" {
			warnOpenCodeCommandUnsupported(p, filepath.ToSlash(rel), body, nil)
		}
		writeCommandFile(p, origin, destRoot, name, namespace, description, hint, []byte(body))
		return nil
	})
	if err != nil {
		p.warn("skipped commands in %s: %v", srcDir, err)
	}
}

func writeSkillRoot(p *planner, origin, root, destRoot string) {
	if !existingDir(root) {
		return
	}
	// A configured path may point directly at one skill directory rather than
	// a directory of skills.
	if existingFile(filepath.Join(root, "SKILL.md")) {
		writeTreeSkill(p, origin, root, destRoot, filepath.Base(root))
		return
	}
	// Root-level *.md files are flat skills.
	if entries, err := readDirSorted(root); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			writeFlatSkill(p, origin, filepath.Join(root, entry.Name()), destRoot, id)
		}
	}
	// Nested SKILL.md files (bounded depth) become directory skills.
	rootAbs := normalizePath(root)
	_ = filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if path == rootAbs {
				return nil
			}
			rel, _ := filepath.Rel(rootAbs, path)
			if strings.Count(filepath.ToSlash(rel), "/") >= 6 {
				return filepath.SkipDir
			}
			if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			if existingFile(filepath.Join(path, "SKILL.md")) {
				writeTreeSkill(p, origin, path, destRoot, filepath.Base(path))
				return filepath.SkipDir
			}
			return nil
		}
		return nil
	})
}

// Skills matching is case-insensitive; keep a helper for SKILL.MD variants.
func writeAgentFile(p *planner, origin, destRoot, name string, front sanitizedAgentFrontmatter, body string) {
	name = sanitizeName(name)
	if name == "" {
		return
	}
	front.Name = name
	path := filepath.Join(destRoot, "agents", name+".md")
	p.addFile(origin, path, renderAgentFile(front, body), defaultWritePerm, kindAgent, 1)
}

func parseJSONFile(path string) (map[string]any, error) {
	data, err := osReadFile(path)
	if err != nil {
		return nil, err
	}
	clean, err := stripJSONC(data)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(clean, &root); err != nil {
		return nil, err
	}
	return root, nil
}
