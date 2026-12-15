package importcompat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type planner struct {
	opts      Options
	plan      *Plan
	writeIdx  map[string]int
	warned    map[string]bool
	skillSeen map[string]bool
}

func newPlanner(opts Options) *planner {
	return &planner{
		opts: opts,
		plan: &Plan{
			Source: opts.Source,
			Scope:  opts.Scope,
			Counts: make(map[string]int),
		},
		writeIdx:  make(map[string]int),
		warned:    make(map[string]bool),
		skillSeen: make(map[string]bool),
	}
}

func (p *planner) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if msg == "" || p.warned[msg] {
		return
	}
	p.warned[msg] = true
	p.plan.Warnings = append(p.plan.Warnings, msg)
}

func (p *planner) readProjected(path string) ([]byte, bool, error) {
	if idx, ok := p.writeIdx[path]; ok {
		return append([]byte(nil), p.plan.Writes[idx].Data...), true, nil
	}
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func (p *planner) stageWrite(w FileWrite) {
	if w.Mode == 0 {
		w.Mode = defaultWritePerm
	}
	if idx, ok := p.writeIdx[w.Path]; ok {
		p.plan.Writes[idx] = w
		return
	}
	p.writeIdx[w.Path] = len(p.plan.Writes)
	p.plan.Writes = append(p.plan.Writes, w)
}

// addFile adds one converted file. Existing differing files are skipped unless
// Force is set. It reports whether a write was staged.
func (p *planner) addFile(origin, dest string, data []byte, mode fs.FileMode, kind string, count int) bool {
	if len(data) == 0 {
		return false
	}
	dest = normalizePath(dest)
	existing, exists, err := p.readProjected(dest)
	if err != nil {
		p.warn("skipped %s: %v", dest, err)
		return false
	}
	if exists {
		if bytes.Equal(existing, data) {
			return false
		}
		if !p.opts.Force {
			p.warn("skipped %s: already exists (use --force to overwrite)", dest)
			return false
		}
		p.warn("replaced %s from %s", dest, origin)
	}
	if mode == 0 {
		mode = defaultWritePerm
	}
	p.stageWrite(FileWrite{Path: dest, Data: data, Mode: mode, Kind: kind, Origin: origin})
	if count <= 0 {
		count = 1
	}
	p.plan.bump(kind, count)
	return true
}

type treeFile struct {
	rel  string
	abs  string
	mode fs.FileMode
}

func collectTreeFiles(root string) ([]treeFile, error) {
	var files []treeFile
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (name == ".git" || name == "node_modules" || name == "__pycache__") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, statErr := entry.Info()
		if entry.Type()&os.ModeSymlink != 0 {
			// Follow file symlinks so the copied file gets its target's mode
			// and directory links are skipped.
			info, statErr = os.Stat(path)
			if statErr != nil || info.IsDir() {
				return nil
			}
		}
		mode := fs.FileMode(0o644)
		if statErr == nil {
			mode = info.Mode().Perm()
			if mode == 0 {
				mode = 0o644
			}
		}
		files = append(files, treeFile{rel: filepath.ToSlash(rel), abs: path, mode: mode})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, nil
}

// addTree copies a directory of files (a skill bundle) as one unit. If any
// destination file conflicts and Force is false, the whole tree is skipped to
// avoid partial skills.
func (p *planner) addTree(origin, srcDir, destDir, kind string, transform func(rel string, data []byte) ([]byte, error)) bool {
	files, err := collectTreeFiles(srcDir)
	if err != nil {
		p.warn("skipped %s: %v", srcDir, err)
		return false
	}
	type planned struct {
		path string
		data []byte
		mode fs.FileMode
	}
	var pending []planned
	for _, f := range files {
		data, err := os.ReadFile(f.abs)
		if err != nil {
			p.warn("skipped %s: %v", f.abs, err)
			return false
		}
		if transform != nil {
			transformed, err := transform(f.rel, data)
			if err != nil {
				p.warn("skipped %s: %v", f.abs, err)
				return false
			}
			data = transformed
		}
		dest := normalizePath(filepath.Join(destDir, filepath.FromSlash(f.rel)))
		existing, exists, err := p.readProjected(dest)
		if err != nil {
			p.warn("skipped %s: %v", dest, err)
			return false
		}
		if exists && !bytes.Equal(existing, data) && !p.opts.Force {
			p.warn("skipped %s: %s already exists (use --force to overwrite)", dest, kind)
			return false
		}
		pending = append(pending, planned{path: dest, data: data, mode: f.mode})
	}
	wrote := false
	for _, f := range pending {
		existing, exists, _ := p.readProjected(f.path)
		if exists && bytes.Equal(existing, f.data) {
			continue
		}
		if exists && p.opts.Force {
			p.warn("replaced %s from %s", f.path, origin)
		}
		p.stageWrite(FileWrite{Path: f.path, Data: f.data, Mode: f.mode, Kind: kind, Origin: origin})
		wrote = true
	}
	if wrote {
		p.plan.bump(kind, 1)
	}
	return wrote
}

// importInstruction places an instruction document into San's instruction
// graph. It prefers AGENTS.md when that file is not present yet; otherwise it
// writes a dedicated rule file so existing instructions are not clobbered.
func (p *planner) importInstruction(origin, sanRoot, agentsPath, sourceLabel, content string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	agentsPath = normalizePath(agentsPath)
	existingAgents, exists, err := p.readProjected(agentsPath)
	if err == nil && !exists {
		p.addFile(origin, agentsPath, []byte(content+"\n"), defaultWritePerm, kindInstruction, 1)
		return
	}
	if exists && bytes.Contains(existingAgents, []byte(content)) {
		return
	}
	// Existing AGENTS.md: keep it intact and add the imported text as a rule,
	// which San loads after AGENTS.md.
	rulesDir := filepath.Join(sanRoot, "rules")
	slug := sanitizeName(sourceLabel)
	if slug == "" {
		slug = "instruction"
	}
	// If a rule with the same name already contains the same text, treat the
	// import as up to date.
	for _, candidate := range []string{slug + ".md", "imported-" + slug + ".md"} {
		if existing, ok, _ := p.readProjected(filepath.Join(rulesDir, candidate)); ok && bytes.Contains(existing, []byte(content)) {
			return
		}
	}
	rulePath := filepath.Join(rulesDir, uniqueRuleFilename("imported", sourceLabel, 0))
	for i := 1; i < 100; i++ {
		if _, ok, _ := p.readProjected(rulePath); !ok {
			break
		}
		rulePath = filepath.Join(rulesDir, uniqueRuleFilename("imported", sourceLabel, i))
	}
	body := fmt.Sprintf("<!-- Imported from %s -->\n\n%s\n", sourceLabel, content)
	p.addFile(origin, rulePath, []byte(body), defaultWritePerm, kindRule, 1)
}

// addRuleFile copies a standalone rule markdown file into .san/rules.
func (p *planner) addRuleFile(origin, destDir, filename string, content []byte) {
	if len(bytes.TrimSpace(content)) == 0 {
		return
	}
	clean := sanitizeFilename(filename)
	if clean == "" {
		clean = "rule.md"
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".md") {
		clean += ".md"
	}
	p.addFile(origin, filepath.Join(destDir, clean), content, defaultWritePerm, kindRule, 1)
}

func sanitizeFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, " ", "-")
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// mergeSettings applies a SettingsPatch to a San settings JSON file at path.
func (p *planner) mergeSettings(origin, path string, patch SettingsPatch) {
	if patch.empty() {
		return
	}
	path = normalizePath(path)
	existing, exists, err := p.readProjected(path)
	if err != nil {
		p.warn("skipped settings merge at %s: %v", path, err)
		return
	}
	root := map[string]any{}
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			p.warn("skipped settings merge at %s: invalid JSON (%v)", path, err)
			return
		}
	}
	if root == nil {
		root = map[string]any{}
	}
	changed := false

	// permissions
	perms := mapFromAny(root["permissions"])
	if perms == nil {
		perms = map[string]any{}
	}
	if len(patch.Allow) > 0 {
		if n := appendUniqueStrings(perms, "allow", patch.Allow); n > 0 {
			p.plan.bump(kindPermission, n)
			changed = true
		}
	}
	if len(patch.Ask) > 0 {
		if n := appendUniqueStrings(perms, "ask", patch.Ask); n > 0 {
			p.plan.bump(kindPermission, n)
			changed = true
		}
	}
	if len(patch.Deny) > 0 {
		if n := appendUniqueStrings(perms, "deny", patch.Deny); n > 0 {
			p.plan.bump(kindPermission, n)
			changed = true
		}
	}
	if patch.DefaultMode != "" {
		if s, _ := perms["defaultMode"].(string); strings.TrimSpace(s) == "" {
			perms["defaultMode"] = patch.DefaultMode
			p.plan.bump(kindSetting, 1)
			changed = true
		}
	}
	if len(perms) > 0 {
		root["permissions"] = perms
	}

	if patch.Model != "" {
		if s, _ := root["model"].(string); s == "" {
			root["model"] = patch.Model
			p.plan.bump(kindSetting, 1)
			changed = true
		}
	}
	if patch.SubagentModel != "" {
		if s, _ := root["subagentModel"].(string); s == "" {
			root["subagentModel"] = patch.SubagentModel
			p.plan.bump(kindSetting, 1)
			changed = true
		}
	}
	if len(patch.Env) > 0 {
		env := mapFromAny(root["env"])
		if env == nil {
			env = map[string]any{}
		}
		for _, k := range sortedKeys(patch.Env) {
			if _, exists := env[k]; exists {
				continue
			}
			env[k] = patch.Env[k]
			p.plan.bump(kindEnv, 1)
			changed = true
		}
		if len(env) > 0 {
			root["env"] = env
		}
	}
	if len(patch.DisabledTools) > 0 {
		disabled := mapFromAny(root["disabledTools"])
		if disabled == nil {
			disabled = map[string]any{}
		}
		for _, name := range sortedKeys(patch.DisabledTools) {
			if _, exists := disabled[name]; exists {
				continue
			}
			disabled[name] = patch.DisabledTools[name]
			changed = true
		}
		if len(disabled) > 0 {
			root["disabledTools"] = disabled
		}
	}
	if len(patch.Hooks) > 0 {
		hooks := mapFromAny(root["hooks"])
		if hooks == nil {
			hooks = map[string]any{}
		}
		for _, event := range sortedKeys(patch.Hooks) {
			groups := patch.Hooks[event]
			if len(groups) == 0 {
				continue
			}
			var list []any
			if raw, ok := hooks[event].([]any); ok {
				list = raw
			}
			for _, group := range groups {
				encoded, err := json.Marshal(group)
				if err != nil {
					continue
				}
				var asAny any
				if err := json.Unmarshal(encoded, &asAny); err != nil {
					continue
				}
				dup := false
				for _, existingGroup := range list {
					if sameJSON(existingGroup, asAny) {
						dup = true
						break
					}
				}
				if dup {
					continue
				}
				list = append(list, asAny)
				p.plan.bump(kindHook, len(group.Hooks))
				changed = true
			}
			if len(list) > 0 {
				hooks[event] = list
			}
		}
		if len(hooks) > 0 {
			root["hooks"] = hooks
		}
	}

	if !changed {
		return
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		p.warn("skipped settings merge at %s: %v", path, err)
		return
	}
	data = append(data, '\n')
	if exists && bytes.Equal(existing, data) {
		return
	}
	p.stageWrite(FileWrite{Path: path, Data: data, Mode: defaultWritePerm, Kind: kindSetting, Origin: origin})
}

func appendUniqueStrings(obj map[string]any, key string, values []string) int {
	var list []any
	switch raw := obj[key].(type) {
	case []any:
		list = raw
	case []string:
		for _, s := range raw {
			list = append(list, s)
		}
	}
	seen := make(map[string]bool, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			seen[s] = true
		}
	}
	added := 0
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		list = append(list, v)
		seen[v] = true
		added++
	}
	if len(list) > 0 {
		obj[key] = list
	}
	return added
}

func mapFromAny(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case map[string]string:
		out := make(map[string]any, len(m))
		for k, value := range m {
			out[k] = value
		}
		return out
	}
	return nil
}

func sameJSON(a, b any) bool {
	aj, err1 := json.Marshal(a)
	bj, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(aj, bj)
}

// mergeMCP applies MCP server definitions to a San mcp.json file.
func (p *planner) mergeMCP(origin, path string, servers map[string]MCPServer) {
	if len(servers) == 0 {
		return
	}
	path = normalizePath(path)
	existing, exists, err := p.readProjected(path)
	if err != nil {
		p.warn("skipped MCP merge at %s: %v", path, err)
		return
	}
	root := map[string]any{}
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			p.warn("skipped MCP merge at %s: invalid JSON (%v)", path, err)
			return
		}
	}
	entries := mapFromAny(root["mcpServers"])
	if entries == nil {
		entries = map[string]any{}
	}
	changed := false
	for _, name := range sortedKeys(servers) {
		server := servers[name]
		if server.Command == "" && server.URL == "" {
			p.warn("skipped MCP server %q: missing command and url", name)
			continue
		}
		encoded, err := json.Marshal(server)
		if err != nil {
			p.warn("skipped MCP server %q: %v", name, err)
			continue
		}
		var asAny any
		_ = json.Unmarshal(encoded, &asAny)
		if current, exists := entries[name]; exists {
			if sameJSON(current, asAny) {
				continue
			}
			if !p.opts.Force {
				p.warn("skipped MCP server %q at %s: already exists with different settings (use --force to overwrite)", name, path)
				continue
			}
			p.warn("replaced MCP server %q at %s", name, path)
		}
		entries[name] = asAny
		p.plan.bump(kindMCP, 1)
		changed = true
	}
	if !changed {
		return
	}
	root["mcpServers"] = entries
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		p.warn("skipped MCP merge at %s: %v", path, err)
		return
	}
	data = append(data, '\n')
	p.stageWrite(FileWrite{Path: path, Data: data, Mode: defaultWritePerm, Kind: kindMCP, Origin: origin})
}
