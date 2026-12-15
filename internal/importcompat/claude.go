package importcompat

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func planClaude(p *planner) {
	opts := p.opts
	home := opts.HomeDir
	projectRoot := opts.projectRoot()
	claudeHome := strings.TrimSpace(opts.env("CLAUDE_CONFIG_DIR"))
	if claudeHome == "" {
		claudeHome = filepath.Join(home, ".claude")
	} else {
		claudeHome = expandHome(claudeHome, home)
	}

	if opts.hasUser() {
		userSan := opts.userSanRoot()
		planClaudeScope(p, "user", claudeHome, userSan, projectRoot, filepath.Join(userSan, "settings.json"))
		if inst := filepath.Join(claudeHome, "CLAUDE.md"); existingFile(inst) {
			if data, err := osReadFile(inst); err == nil {
				p.importInstruction("claude", userSan, filepath.Join(userSan, "AGENTS.md"), "claude-code", string(data))
			}
		}
		// ~/.claude.json stores personal MCP servers (user scope) and
		// per-project local-scope servers under projects.<path>.mcpServers.
		claudeJSON := filepath.Join(home, ".claude.json")
		if data, err := parseJSONFile(claudeJSON); err == nil {
			servers := convertClaudeMCPServers(p, mapFromAny(data["mcpServers"]), projectRoot)
			p.mergeMCP("claude", filepath.Join(userSan, "mcp.json"), servers)
			if opts.hasProject() {
				if local := claudeLocalProjectMCPServers(p, mapFromAny(data["projects"]), opts.WorkDir, projectRoot); len(local) > 0 {
					p.mergeMCP("claude", filepath.Join(opts.localSanRoot(), "mcp.local.json"), local)
				}
			}
		} else if err != nil && !os.IsNotExist(err) {
			p.warn("skipped %s: %v", claudeJSON, err)
		}
	}

	if opts.hasProject() {
		projectSan := opts.projectSanRoot()
		claudeProject := filepath.Join(projectRoot, ".claude")
		planClaudeScope(p, "project", claudeProject, projectSan, projectRoot, filepath.Join(projectSan, "settings.json"))
		// .claude/settings.local.json → .san/settings.local.json
		convertClaudeSettings(p, filepath.Join(claudeProject, "settings.local.json"), filepath.Join(opts.localSanRoot(), "settings.local.json"))
		if inst := filepath.Join(projectRoot, "CLAUDE.md"); existingFile(inst) {
			if data, err := osReadFile(inst); err == nil {
				p.importInstruction("claude", projectSan, filepath.Join(projectRoot, "AGENTS.md"), "claude-code", string(data))
			}
		}
		mcpFile := filepath.Join(projectRoot, ".mcp.json")
		if data, err := parseJSONFile(mcpFile); err == nil {
			servers := convertClaudeMCPServers(p, mapFromAny(data["mcpServers"]), projectRoot)
			p.mergeMCP("claude", filepath.Join(projectSan, "mcp.json"), servers)
		} else if err != nil && !os.IsNotExist(err) {
			p.warn("skipped %s: %v", mcpFile, err)
		}
	}
}

func planClaudeScope(p *planner, scopeLabel, claudeDir, destSanRoot, projectRoot, settingsPath string) {
	// Rules directory: .claude/rules/*.md
	rulesDir := filepath.Join(claudeDir, "rules")
	if entries, err := readDirSorted(rulesDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
				continue
			}
			data, err := osReadFile(filepath.Join(rulesDir, entry.Name()))
			if err != nil {
				continue
			}
			p.addRuleFile("claude", filepath.Join(destSanRoot, "rules"), entry.Name(), data)
		}
	}

	// Skills.
	writeSkillRoot(p, "claude", filepath.Join(claudeDir, "skills"), destSanRoot)
	// Commands (legacy single-file prompts; Claude still loads them).
	writeListedCommands(p, "claude", filepath.Join(claudeDir, "commands"), destSanRoot)
	// Subagents.
	writeClaudeAgents(p, filepath.Join(claudeDir, "agents"), destSanRoot)
	// Settings.
	convertClaudeSettings(p, filepath.Join(claudeDir, "settings.json"), settingsPath)
}

func writeClaudeAgents(p *planner, srcDir, destSanRoot string) {
	if !existingDir(srcDir) {
		return
	}
	_ = filepath.WalkDir(srcDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			return nil
		}
		data, readErr := osReadFile(path)
		if readErr != nil {
			return nil
		}
		fields, body, parseErr := parseFrontmatter(data)
		if parseErr != nil {
			p.warn("skipped agent %s: %v", path, parseErr)
			return nil
		}
		name := stringField(fields, "name")
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		front := sanitizedAgentFrontmatter{
			Name:        name,
			Description: stringField(fields, "description"),
			Color:       stringField(fields, "color"),
			WhenToUse:   stringField(fields, "when_to_use", "when-to-use"),
			Model:       normalizeAgentModel(stringField(fields, "model")),
			Mode:        normalizeAgentMode(stringField(fields, "permissionMode", "permission-mode", "permission_mode", "mode")),
			AllowTools:  stringList(firstPresent(fields, "tools", "allow_tools", "allowed-tools", "allowed_tools"), true),
			DenyTools:   stringList(firstPresent(fields, "disallowedTools", "disallowed_tools", "deny_tools", "denied-tools", "deny-tools"), true),
			Skills:      stringList(fields["skills"], true),
			McpServers:  stringList(firstPresent(fields, "mcpServers", "mcp_servers", "mcp-servers"), true),
			MaxSteps:    intField(fields, "maxTurns", "max_turns", "max-steps", "max_steps"),
		}
		writeAgentFile(p, "claude", destSanRoot, name, front, body)
		return nil
	})
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			return v
		}
	}
	return nil
}

func normalizeAgentModel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Claude model aliases and full ids are both valid in San's agent model
	// field; preserve them. Strip a Claude "model: " prefix occasionally seen
	// in hand-written definitions.
	raw = strings.TrimPrefix(raw, "model:")
	return strings.TrimSpace(raw)
}

func convertClaudeSettings(p *planner, sourcePath, targetPath string) {
	data, err := parseJSONFile(sourcePath)
	if err != nil {
		if !os.IsNotExist(err) {
			p.warn("skipped %s: %v", sourcePath, err)
		}
		return
	}
	patch := SettingsPatch{
		Env: stringMapRaw(data["env"]),
	}
	perms := mapFromAny(data["permissions"])
	if perms != nil {
		patch.Allow = stringList(perms["allow"], false)
		patch.Ask = stringList(perms["ask"], false)
		patch.Deny = stringList(perms["deny"], false)
		if mode := stringField(perms, "defaultMode"); mode != "" {
			patch.DefaultMode = claudeDefaultMode(mode)
		}
		if dirs := stringList(perms["additionalDirectories"], false); len(dirs) > 0 {
			p.warn("skipped permissions.additionalDirectories in %s: San does not persist extra working directories in settings.json", sourcePath)
		}
	}
	patch.Model = claudeModelID(stringField(data, "model"))
	if hooks := mapFromAny(data["hooks"]); len(hooks) > 0 {
		patch.Hooks = convertHookEvents(p, "claude", hooks, normalizeHookMatcher, nil)
	}
	p.mergeSettings("claude", targetPath, patch)
}

func claudeDefaultMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "":
		return ""
	case "default", "normal":
		return "normal"
	case "acceptedits", "accept-edits", "accept_edits", "edit":
		return "auto-accept"
	case "plan", "readonly", "read-only":
		return "read-only"
	case "bypasspermissions", "bypass-permissions", "bypass", "yolo":
		return "bypass"
	case "dontask", "dont-ask", "dont_ask":
		return "dont-ask"
	case "auto":
		return "auto-pilot"
	default:
		return "normal"
	}
}

func claudeModelID(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	if strings.Contains(model, "/") {
		if _, last, ok := strings.Cut(model, "/"); ok {
			model = last
		}
	}
	if i := strings.IndexByte(model, '#'); i >= 0 {
		model = model[:i]
	}
	return strings.TrimSpace(model)
}

func convertClaudeMCPServers(p *planner, raw map[string]any, projectRoot string) map[string]MCPServer {
	if len(raw) == 0 {
		return nil
	}
	out := map[string]MCPServer{}
	for _, name := range sortedKeys(raw) {
		entry := asStringMap(raw[name])
		if entry == nil {
			p.warn("skipped MCP server %q: entry is not an object", name)
			continue
		}
		typ := strings.ToLower(stringField(entry, "type"))
		server := MCPServer{}
		switch typ {
		case "", "stdio":
			server.Type = "stdio"
			server.Command = stringField(entry, "command")
			server.Args = stringList(entry["args"], false)
			server.Env = stringMapRaw(entry["env"])
			if server.Command == "" {
				p.warn("skipped MCP server %q: missing command", name)
				continue
			}
		case "http", "streamable-http":
			server.Type = "http"
			server.URL = stringField(entry, "url")
			server.Headers = stringMapRaw(entry["headers"])
			if server.URL == "" {
				p.warn("skipped MCP server %q: missing url", name)
				continue
			}
		case "sse":
			server.Type = "sse"
			server.URL = stringField(entry, "url")
			server.Headers = stringMapRaw(entry["headers"])
			if server.URL == "" {
				p.warn("skipped MCP server %q: missing url", name)
				continue
			}
		default:
			p.warn("skipped MCP server %q: transport %q is not supported by San", name, typ)
			continue
		}
		server.Command = rewriteClaudeProjectDir(server.Command, projectRoot)
		for i := range server.Args {
			server.Args[i] = rewriteClaudeProjectDir(server.Args[i], projectRoot)
		}
		server.URL = rewriteClaudeProjectDir(server.URL, projectRoot)
		for k, v := range server.Env {
			server.Env[k] = rewriteClaudeProjectDir(v, projectRoot)
		}
		for k, v := range server.Headers {
			server.Headers[k] = rewriteClaudeProjectDir(v, projectRoot)
		}
		if stringField(entry, "headersHelper", "headers_helper") != "" {
			p.warn("MCP server %q uses headersHelper; San does not run dynamic header helpers", name)
		}
		out[name] = server
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var claudeProjectDirDefaultRe = regexp.MustCompile(`\$\{CLAUDE_PROJECT_DIR:-[^}]*\}`)

func rewriteClaudeProjectDir(s, projectRoot string) string {
	if s == "" || projectRoot == "" {
		return s
	}
	s = claudeProjectDirDefaultRe.ReplaceAllString(s, projectRoot)
	s = strings.ReplaceAll(s, "${CLAUDE_PROJECT_DIR}", projectRoot)
	s = strings.ReplaceAll(s, "$CLAUDE_PROJECT_DIR", projectRoot)
	return s
}

func claudeLocalProjectMCPServers(p *planner, projects map[string]any, workDir, projectRoot string) map[string]MCPServer {
	if len(projects) == 0 {
		return nil
	}
	out := map[string]MCPServer{}
	for _, key := range sortedKeys(projects) {
		normalized := normalizePath(key)
		if normalized != normalizePath(workDir) && normalized != normalizePath(projectRoot) {
			continue
		}
		entry := asStringMap(projects[key])
		if entry == nil {
			continue
		}
		for name, server := range convertClaudeMCPServers(p, mapFromAny(entry["mcpServers"]), projectRoot) {
			out[name] = server
		}
		if len(out) > 0 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var _ = fmt.Sprintf
var _ = os.ReadFile
