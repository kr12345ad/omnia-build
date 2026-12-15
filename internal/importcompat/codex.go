package importcompat

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

func planCodex(p *planner) {
	opts := p.opts
	home := opts.HomeDir
	codexHome := strings.TrimSpace(opts.env("CODEX_HOME"))
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	} else {
		codexHome = expandHome(codexHome, home)
	}
	projectRoot := opts.projectRoot()

	if opts.hasUser() {
		userSan := opts.userSanRoot()
		planCodexScope(p, "user", codexHome, userSan, projectRoot, codexHome)
		planCodexInstructions(p, "user", codexHome, userSan)
		// Global skills live in ~/.agents/skills; older Codex layouts used
		// $CODEX_HOME/skills.
		writeSkillRoot(p, "codex", filepath.Join(home, ".agents", "skills"), userSan)
		writeSkillRoot(p, "codex", filepath.Join(codexHome, "skills"), userSan)
		writeListedCommands(p, "codex", filepath.Join(codexHome, "prompts"), userSan)
	}
	if opts.hasProject() {
		root := projectRoot
		projectSan := opts.projectSanRoot()
		projectCodex := filepath.Join(root, ".codex")
		planCodexScope(p, "project", projectCodex, projectSan, root, codexHome)
		writeSkillRoot(p, "codex", filepath.Join(root, ".agents", "skills"), projectSan)
		writeSkillRoot(p, "codex", filepath.Join(projectCodex, "skills"), projectSan)
		writeListedCommands(p, "codex", filepath.Join(projectCodex, "prompts"), projectSan)
		planCodexInstructions(p, "project", root, projectSan)
	}
}

func planCodexScope(p *planner, scope, codexDir, destSanRoot, projectRoot, codexHome string) {
	configPath := filepath.Join(codexDir, "config.toml")
	meta, err := loadTOMLMap(configPath)
	if err != nil {
		if !os.IsNotExist(err) {
			p.warn("skipped %s: %v", configPath, err)
		}
	} else {
		plain := map[string]any(meta)
		patch := SettingsPatch{}
		if model := stringField(plain, "model"); model != "" {
			patch.Model = claudeModelID(model)
		}
		if approval := stringField(plain, "approval_policy", "approvalPolicy"); approval != "" {
			sandbox := stringField(plain, "sandbox_mode", "sandboxMode")
			patch.DefaultMode = codexDefaultMode(approval, sandbox)
		} else if sandbox := stringField(plain, "sandbox_mode", "sandboxMode"); sandbox != "" {
			patch.DefaultMode = codexDefaultMode("on-request", sandbox)
		}
		if instructions := stringField(plain, "developer_instructions", "developerInstructions"); instructions != "" {
			p.addRuleFile("codex", filepath.Join(destSanRoot, "rules"), "codex-developer-instructions.md", []byte(instructions+"\n"))
		}
		if rel := stringField(plain, "model_instructions_file", "modelInstructionsFile"); rel != "" {
			path := expandHome(rel, p.opts.HomeDir)
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(configPath), path)
			}
			if data, readErr := osReadFile(path); readErr == nil {
				p.addRuleFile("codex", filepath.Join(destSanRoot, "rules"), "codex-model-instructions.md", data)
				p.warn("Codex model_instructions_file imported as a San rule; it replaced Codex's base prompt, so review instruction priority")
			} else {
				p.warn("skipped Codex model_instructions_file %q: %v", rel, readErr)
			}
		}
		if shellPolicy := mapFromAny(plain["shell_environment_policy"]); shellPolicy != nil {
			if set := stringMapRaw(shellPolicy["set"]); len(set) > 0 {
				patch.Env = mergeStringMaps(patch.Env, set)
			}
		}
		if agents := mapFromAny(plain["agents"]); agents != nil {
			if sub := stringField(agents, "default_subagent_model", "defaultSubagentModel"); sub != "" {
				patch.SubagentModel = claudeModelID(sub)
			}
		}
		if rawHooks := mapFromAny(plain["hooks"]); len(rawHooks) > 0 {
			patch.Hooks = convertHookEvents(p, "codex", rawHooks, codexHookMatcher, func(s string) string {
				return rewriteCodexHome(s, codexHome)
			})
		}
		if serversRaw := mapFromAny(plain["mcp_servers"]); len(serversRaw) > 0 {
			servers := convertCodexMCPServers(p, serversRaw, codexHome)
			p.mergeMCP("codex", filepath.Join(destSanRoot, "mcp.json"), servers)
		}
		if providers := mapFromAny(plain["model_providers"]); len(providers) > 0 {
			active := stringField(plain, "model_provider", "modelProvider")
			for id := range providers {
				if id == "openai" || id == "ollama" || id == "lmstudio" {
					continue
				}
				if active == "" || active == id {
					p.warn("Codex custom model provider %q was not imported; configure it in /models (Providers tab)", id)
				}
			}
		}
		if fallback := stringList(plain["project_doc_fallback_filenames"], false); len(fallback) > 0 && p.opts.hasProject() {
			importCodexFallbackDocs(p, projectRoot, fallback)
		}
		p.mergeSettings("codex", filepath.Join(destSanRoot, "settings.json"), patch)
	}

	writeCodexAgentsDir(p, filepath.Join(codexDir, "agents"), destSanRoot)

	// Hooks may live in hooks.json, outside config.toml.
	hooksPath := filepath.Join(codexDir, "hooks.json")
	if root, err := parseJSONFile(hooksPath); err == nil {
		if rawHooks := mapFromAny(root["hooks"]); len(rawHooks) > 0 {
			patch := SettingsPatch{Hooks: convertHookEvents(p, "codex", rawHooks, codexHookMatcher, func(s string) string {
				return rewriteCodexHome(s, codexHome)
			})}
			p.mergeSettings("codex", filepath.Join(destSanRoot, "settings.json"), patch)
		}
	} else if err != nil && !os.IsNotExist(err) {
		p.warn("skipped %s: %v", hooksPath, err)
	}

	// Experimental Codex execpolicy Starlark rules.
	planCodexRulesDir(p, filepath.Join(codexDir, "rules"), filepath.Join(destSanRoot, "settings.json"))
}

func loadTOMLMap(path string) (map[string]any, error) {
	data, err := osReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if _, err := toml.Decode(string(data), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func codexDefaultMode(approval, sandbox string) string {
	approval = strings.ToLower(strings.TrimSpace(approval))
	sandbox = strings.ToLower(strings.TrimSpace(sandbox))
	switch sandbox {
	case "read-only":
		return "read-only"
	case "danger-full-access":
		if approval == "never" {
			return "bypass"
		}
		return "auto-accept"
	case "workspace-write":
		if approval == "never" {
			return "auto-accept"
		}
		return "auto-accept"
	}
	if approval == "never" {
		return "auto-accept"
	}
	return ""
}

func codexAgentsPath(sanRoot, scope string) string {
	if scope == "project" {
		return filepath.Join(filepath.Dir(sanRoot), "AGENTS.md")
	}
	return filepath.Join(sanRoot, "AGENTS.md")
}

func planCodexInstructions(p *planner, scope, srcDir, destSanRoot string) {
	base := filepath.Join(srcDir, "AGENTS.md")
	override := filepath.Join(srcDir, "AGENTS.override.md")
	if scope == "project" {
		// Codex prefers AGENTS.override.md over AGENTS.md. San already reads
		// AGENTS.md, so the override is imported as a rule which loads later.
		if existingFile(override) {
			if data, err := osReadFile(override); err == nil {
				if existingFile(base) {
					p.addRuleFile("codex", filepath.Join(destSanRoot, "rules"), "codex-agents-override.md", data)
				} else {
					p.importInstruction("codex", destSanRoot, codexAgentsPath(destSanRoot, scope), "codex", string(data))
				}
			}
		}
		return
	}
	// User scope: Codex reads AGENTS.override.md instead of AGENTS.md.
	if existingFile(override) {
		if data, err := osReadFile(override); err == nil {
			p.importInstruction("codex", destSanRoot, codexAgentsPath(destSanRoot, scope), "codex", string(data))
		}
		return
	}
	if existingFile(base) {
		if data, err := osReadFile(base); err == nil {
			p.importInstruction("codex", destSanRoot, codexAgentsPath(destSanRoot, scope), "codex", string(data))
		}
	}
}

func importCodexFallbackDocs(p *planner, projectRoot string, fallbacks []string) {
	if existingFile(filepath.Join(projectRoot, "AGENTS.md")) || existingFile(filepath.Join(projectRoot, "AGENTS.override.md")) {
		return
	}
	for _, name := range fallbacks {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		path := filepath.Join(projectRoot, expandHome(name, p.opts.HomeDir))
		if !existingFile(path) {
			continue
		}
		if data, err := osReadFile(path); err == nil {
			p.importInstruction("codex", p.opts.projectSanRoot(), filepath.Join(projectRoot, "AGENTS.md"), "codex fallback "+name, string(data))
		}
		return
	}
}

func rewriteCodexHome(s, codexHome string) string {
	if s == "" || codexHome == "" {
		return s
	}
	s = strings.ReplaceAll(s, "${CODEX_HOME}", codexHome)
	s = strings.ReplaceAll(s, "$CODEX_HOME", codexHome)
	return s
}

func codexHookMatcher(matcher string) string {
	matcher = normalizeHookMatcher(matcher)
	// Codex uses apply_patch and exec_command as tool names; San names these
	// Patch and Bash. Preserve regex matchers by replacing exact tokens.
	if matcher == "^apply_patch$" {
		return "^Patch$"
	}
	if matcher == "apply_patch" {
		return "Patch"
	}
	if matcher == "exec_command" {
		return "Bash"
	}
	matcher = strings.ReplaceAll(matcher, "|apply_patch", "|Patch")
	matcher = strings.ReplaceAll(matcher, "apply_patch|", "Patch|")
	matcher = strings.ReplaceAll(matcher, "|exec_command", "|Bash")
	matcher = strings.ReplaceAll(matcher, "exec_command|", "Bash|")
	return matcher
}

func convertCodexMCPServers(p *planner, raw map[string]any, codexHome string) map[string]MCPServer {
	out := map[string]MCPServer{}
	for _, name := range sortedKeys(raw) {
		entry := mapFromAny(raw[name])
		if entry == nil {
			continue
		}
		if enabled, ok := boolField(entry, "enabled"); ok && !enabled {
			p.warn("skipped disabled Codex MCP server %q", name)
			continue
		}
		command := rewriteCodexHome(stringField(entry, "command"), codexHome)
		args := stringList(entry["args"], false)
		for i := range args {
			args[i] = rewriteCodexHome(args[i], codexHome)
		}
		url := stringField(entry, "url")
		server := MCPServer{
			Env:     stringMapRaw(entry["env"]),
			Headers: stringMapRaw(entry["http_headers"]),
		}
		if tokens := stringMapRaw(entry["env_http_headers"]); len(tokens) > 0 {
			for header, envName := range tokens {
				if server.Headers == nil {
					server.Headers = map[string]string{}
				}
				server.Headers[header] = "${" + envName + "}"
			}
		}
		if bearerVar := stringField(entry, "bearer_token_env_var", "bearerTokenEnvVar"); bearerVar != "" {
			if server.Headers == nil {
				server.Headers = map[string]string{}
			}
			if _, exists := server.Headers["Authorization"]; !exists {
				server.Headers["Authorization"] = "Bearer ${" + bearerVar + "}"
			}
		}
		if rawVars := asAnySlice(entry["env_vars"]); len(rawVars) > 0 {
			if server.Env == nil {
				server.Env = map[string]string{}
			}
			for _, rawVar := range rawVars {
				switch v := rawVar.(type) {
				case string:
					nameEnv := strings.TrimSpace(v)
					if nameEnv != "" {
						if _, exists := server.Env[nameEnv]; !exists {
							server.Env[nameEnv] = "${" + nameEnv + "}"
						}
					}
				case map[string]any:
					envName := stringField(v, "name")
					source := strings.ToLower(stringField(v, "source"))
					if envName == "" {
						continue
					}
					if source != "" && source != "local" {
						p.warn("Codex MCP server %q env_vars entry %q uses source %q; San forwards local env only", name, envName, source)
						continue
					}
					if _, exists := server.Env[envName]; !exists {
						server.Env[envName] = "${" + envName + "}"
					}
				}
			}
		}
		if url != "" {
			server.Type = "http"
			server.URL = url
		} else if command != "" {
			server.Type = "stdio"
			server.Command = command
			server.Args = args
		} else {
			p.warn("skipped Codex MCP server %q: missing command and url", name)
			continue
		}
		if stringField(entry, "cwd") != "" {
			p.warn("Codex MCP server %q sets cwd; San runs MCP servers from the workspace directory", name)
		}
		out[name] = server
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func writeCodexAgentsDir(p *planner, srcDir, destSanRoot string) {
	if !existingDir(srcDir) {
		return
	}
	_ = filepath.WalkDir(srcDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".toml") {
			return nil
		}
		meta, decodeErr := loadTOMLMap(path)
		if decodeErr != nil {
			p.warn("skipped Codex agent %s: %v", path, decodeErr)
			return nil
		}
		name := sanitizeName(stringField(meta, "name"))
		if name == "" {
			name = sanitizeName(strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())))
		}
		if name == "" {
			return nil
		}
		description := stringField(meta, "description")
		instructions := stringField(meta, "developer_instructions", "developerInstructions")
		if instructions == "" {
			p.warn("skipped Codex agent %q: missing developer_instructions", name)
			return nil
		}
		var deny []string
		if features := mapFromAny(meta["features"]); features != nil {
			if shell, ok := boolField(features, "shell_tool", "shellTool"); ok && !shell {
				deny = append(deny, "Bash")
			}
			if apps, ok := boolField(features, "apps"); ok && !apps {
				// No direct San equivalent; leave tools as-is.
				_ = apps
			}
		}
		model := claudeModelID(stringField(meta, "model"))
		if model == "" {
			model = stringField(meta, "model")
		}
		front := sanitizedAgentFrontmatter{
			Name:        name,
			Description: description,
			Model:       model,
			Mode:        "default",
			DenyTools:   deny,
		}
		writeAgentFile(p, "codex", destSanRoot, name, front, instructions)
		return nil
	})
}

// --- Codex execpolicy .rules ---

func planCodexRulesDir(p *planner, dir, settingsPath string) {
	if !existingDir(dir) {
		return
	}
	patch := SettingsPatch{}
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".rules") {
			return nil
		}
		data, readErr := osReadFile(path)
		if readErr != nil {
			return nil
		}
		rules, parseErr := parseCodexRules(string(data))
		if parseErr != nil {
			p.warn("skipped Codex rules %s: %v", path, parseErr)
			return nil
		}
		for _, rule := range rules {
			switch rule.decision {
			case "allow":
				patch.Allow = appendUnique(patch.Allow, rule.pattern)
			case "prompt":
				patch.Ask = appendUnique(patch.Ask, rule.pattern)
			case "forbidden":
				patch.Deny = appendUnique(patch.Deny, rule.pattern)
			}
		}
		return nil
	})
	p.mergeSettings("codex", settingsPath, patch)
}

type codexRule struct {
	pattern  string
	decision string
}

type ruleToken struct {
	text string
	kind byte // 's' string, 'i' ident, 'p' punctuation
}

func parseCodexRules(src string) ([]codexRule, error) {
	tokens, err := tokenizeStarlark(src)
	if err != nil {
		return nil, err
	}
	var out []codexRule
	for i := 0; i < len(tokens); i++ {
		if tokens[i].kind != 'i' || tokens[i].text != "prefix_rule" {
			continue
		}
		if i+1 >= len(tokens) || tokens[i+1].text != "(" {
			continue
		}
		// find matching close paren
		depth := 1
		j := i + 2
		for j < len(tokens) && depth > 0 {
			if tokens[j].text == "(" {
				depth++
			} else if tokens[j].text == ")" {
				depth--
			}
			if depth == 0 {
				break
			}
			j++
		}
		if depth != 0 {
			return nil, fmt.Errorf("unterminated prefix_rule call")
		}
		call := tokens[i+2 : j]
		patterns, decision, err := parsePrefixRuleArgs(call)
		if err != nil {
			return nil, err
		}
		if decision == "" {
			decision = "allow"
		}
		for _, combo := range patterns {
			if len(combo) == 0 {
				continue
			}
			cmd := strings.Join(combo, " ")
			// Match both the exact prefix and prefix with trailing arguments.
			out = append(out, codexRule{pattern: "Bash(" + cmd + " *)", decision: decision})
			out = append(out, codexRule{pattern: "Bash(" + cmd + ")", decision: decision})
		}
		i = j
	}
	return out, nil
}

func parsePrefixRuleArgs(tokens []ruleToken) (patterns [][]string, decision string, err error) {
	for i := 0; i < len(tokens); {
		if tokens[i].kind != 'i' {
			i++
			continue
		}
		key := tokens[i].text
		i++
		if i >= len(tokens) || tokens[i].text != "=" {
			return nil, "", fmt.Errorf("expected '=' after %s", key)
		}
		i++
		start := i
		depth := 0
		for i < len(tokens) {
			tok := tokens[i]
			if tok.kind == 'p' {
				switch tok.text {
				case "[", "(":
					depth++
				case "]", ")":
					depth--
				case ",":
					if depth == 0 {
						goto valueDone
					}
				}
			}
			i++
		}
	valueDone:
		valueTokens := tokens[start:i]
		switch key {
		case "pattern":
			parsed, perr := parseRulePatternList(valueTokens)
			if perr != nil {
				return nil, "", perr
			}
			patterns = parsed
		case "decision":
			if len(valueTokens) == 1 && valueTokens[0].kind == 's' {
				decision = valueTokens[0].text
			}
		}
		if i < len(tokens) && tokens[i].text == "," {
			i++
		}
	}
	if len(patterns) == 0 {
		return nil, "", fmt.Errorf("prefix_rule has no pattern")
	}
	return patterns, decision, nil
}

func parseRuleAlternativeStrings(tokens []ruleToken) ([]string, error) {
	if len(tokens) < 2 || tokens[0].text != "[" || tokens[len(tokens)-1].text != "]" {
		return nil, fmt.Errorf("alternative list must be a list literal")
	}
	inner := tokens[1 : len(tokens)-1]
	var alts []string
	for i := 0; i < len(inner); {
		tok := inner[i]
		switch {
		case tok.text == ",":
			i++
		case tok.kind == 's':
			alts = append(alts, tok.text)
			i++
		case tok.text == "[":
			depth := 1
			j := i + 1
			for j < len(inner) && depth > 0 {
				if inner[j].text == "[" {
					depth++
				} else if inner[j].text == "]" {
					depth--
				}
				if depth == 0 {
					break
				}
				j++
			}
			if depth != 0 {
				return nil, fmt.Errorf("unterminated nested alternative list")
			}
			sub, err := parseRuleAlternativeStrings(inner[i : j+1])
			if err != nil {
				return nil, err
			}
			alts = append(alts, sub...)
			i = j + 1
		default:
			return nil, fmt.Errorf("unsupported pattern token %q", tok.text)
		}
	}
	return alts, nil
}

func parseRulePatternList(tokens []ruleToken) ([][]string, error) {
	if len(tokens) < 2 || tokens[0].text != "[" || tokens[len(tokens)-1].text != "]" {
		return nil, fmt.Errorf("pattern must be a list literal")
	}
	inner := tokens[1 : len(tokens)-1]
	var parts [][]string
	for i := 0; i < len(inner); {
		tok := inner[i]
		switch {
		case tok.text == ",":
			i++
		case tok.kind == 's':
			parts = append(parts, []string{tok.text})
			i++
		case tok.text == "[":
			depth := 1
			j := i + 1
			for j < len(inner) && depth > 0 {
				if inner[j].text == "[" {
					depth++
				} else if inner[j].text == "]" {
					depth--
				}
				if depth == 0 {
					break
				}
				j++
			}
			if depth != 0 {
				return nil, fmt.Errorf("unterminated nested pattern list")
			}
			alts, err := parseRuleAlternativeStrings(inner[i : j+1])
			if err != nil {
				return nil, err
			}
			if len(alts) == 0 {
				return nil, fmt.Errorf("empty nested pattern list")
			}
			parts = append(parts, alts)
			i = j + 1
		default:
			return nil, fmt.Errorf("unsupported pattern token %q", tok.text)
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty pattern list")
	}
	combos := [][]string{{}}
	for _, part := range parts {
		var next [][]string
		for _, prefix := range combos {
			for _, value := range part {
				row := append(append([]string(nil), prefix...), value)
				next = append(next, row)
				if len(next) > 64 {
					return nil, fmt.Errorf("too many pattern alternatives")
				}
			}
		}
		combos = next
	}
	return combos, nil
}

func tokenizeStarlark(src string) ([]ruleToken, error) {
	var tokens []ruleToken
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '"' || c == '\'':
			quote := c
			i++
			var b strings.Builder
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' && i+1 < len(src) {
					i++
					switch src[i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(src[i])
					}
					i++
					continue
				}
				b.WriteByte(src[i])
				i++
			}
			if i >= len(src) {
				return nil, fmt.Errorf("unterminated string")
			}
			i++
			tokens = append(tokens, ruleToken{text: b.String(), kind: 's'})
		case c == '[' || c == ']' || c == '(' || c == ')' || c == ',' || c == '=':
			tokens = append(tokens, ruleToken{text: string(c), kind: 'p'})
			i++
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_':
			start := i
			for i < len(src) {
				ch := src[i]
				if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
					i++
					continue
				}
				break
			}
			tokens = append(tokens, ruleToken{text: src[start:i], kind: 'i'})
		default:
			i++ // ignore unknown literal tokens (numbers, operators)
		}
	}
	return tokens, nil
}

var _ = fmt.Sprintf
