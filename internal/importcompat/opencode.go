package importcompat

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
)

var openCodeEnvRe = regexp.MustCompile(`\{env:([A-Za-z_][A-Za-z0-9_]*)\}`)

func planOpenCode(p *planner) {
	opts := p.opts
	home := opts.HomeDir
	configDir := opts.env("XDG_CONFIG_HOME")
	if strings.TrimSpace(configDir) != "" {
		configDir = filepath.Join(expandHome(configDir, home), "opencode")
	} else {
		configDir = filepath.Join(home, ".config", "opencode")
	}

	if opts.hasUser() {
		userSan := opts.userSanRoot()
		var configPaths []string
		for _, name := range []string{"opencode.json", "opencode.jsonc"} {
			path := filepath.Join(configDir, name)
			if existingFile(path) {
				configPaths = append(configPaths, path)
			}
		}
		planOpenCodeScope(p, configDir, configPaths, userSan, configDir, opts.projectRoot())
		if existingFile(filepath.Join(configDir, "AGENTS.md")) {
			if data, err := osReadFile(filepath.Join(configDir, "AGENTS.md")); err == nil {
				p.importInstruction("opencode", userSan, filepath.Join(userSan, "AGENTS.md"), "opencode", string(data))
			}
		} else if claudeGlobal := filepath.Join(home, ".claude", "CLAUDE.md"); existingFile(claudeGlobal) {
			if data, err := osReadFile(claudeGlobal); err == nil {
				p.importInstruction("opencode", userSan, filepath.Join(userSan, "AGENTS.md"), "claude-code", string(data))
			}
		}
	}

	if opts.hasProject() {
		root := opts.projectRoot()
		projectSan := opts.projectSanRoot()
		var configPaths []string
		candidates := []string{
			filepath.Join(root, "opencode.json"),
			filepath.Join(root, "opencode.jsonc"),
			filepath.Join(root, ".opencode", "opencode.json"),
			filepath.Join(root, ".opencode", "opencode.jsonc"),
		}
		for _, path := range candidates {
			if existingFile(path) {
				configPaths = append(configPaths, path)
			}
		}
		planOpenCodeScope(p, filepath.Join(root, ".opencode"), configPaths, projectSan, filepath.Join(root, ".opencode"), root)
		if existingFile(filepath.Join(root, "CLAUDE.md")) && !existingFile(filepath.Join(root, "AGENTS.md")) {
			if data, err := osReadFile(filepath.Join(root, "CLAUDE.md")); err == nil {
				p.importInstruction("opencode", projectSan, filepath.Join(root, "AGENTS.md"), "claude-code", string(data))
			}
		}
	}
}

func planOpenCodeScope(p *planner, opencodeDir string, configPaths []string, destSanRoot, baseDir, projectRoot string) {
	// File-backed assets.
	writeSkillRoot(p, "opencode", filepath.Join(opencodeDir, "skills"), destSanRoot)
	writeSkillRoot(p, "opencode", filepath.Join(opencodeDir, "skill"), destSanRoot)
	for _, dirName := range []string{"agents", "agent", "mode", "modes"} {
		writeOpenCodeAgentsDir(p, filepath.Join(opencodeDir, dirName), destSanRoot)
	}
	for _, dirName := range []string{"commands", "command"} {
		writeListedCommands(p, "opencode", filepath.Join(opencodeDir, dirName), destSanRoot)
	}

	// Config-defined assets and settings, in load order.
	acc := newOpenCodeConfigAccumulator()
	for _, path := range configPaths {
		root, err := parseJSONFile(path)
		if err != nil {
			p.warn("skipped %s: %v", path, err)
			continue
		}
		applyOpenCodeConfig(p, acc, root, path, destSanRoot, baseDir, projectRoot)
	}
	acc.finish(p, destSanRoot, baseDir, projectRoot)
}

type openCodeConfigAccumulator struct {
	patch        SettingsPatch
	servers      map[string]MCPServer
	agentEntries map[string]map[string]any
	agentOrder   []string
	commandDefs  map[string]map[string]any
	commandOrder []string
	skillPaths   []string
	instructions []string
	seenInstr    map[string]bool
}

func newOpenCodeConfigAccumulator() *openCodeConfigAccumulator {
	return &openCodeConfigAccumulator{
		servers:      map[string]MCPServer{},
		agentEntries: map[string]map[string]any{},
		commandDefs:  map[string]map[string]any{},
		seenInstr:    map[string]bool{},
	}
}

func applyOpenCodeConfig(p *planner, acc *openCodeConfigAccumulator, root map[string]any, sourcePath, destSanRoot, baseDir, projectRoot string) {
	if model := stringField(root, "model"); model != "" {
		acc.patch.Model = openCodeModelID(model)
	}
	if small := stringField(root, "small_model", "smallModel"); small != "" {
		acc.patch.SubagentModel = openCodeModelRef(small)
	}
	if perm := root["permissions"]; perm != nil {
		addOpenCodePermissionRules(p, &acc.patch, perm, sourcePath)
	}
	if perm := root["permission"]; perm != nil {
		addOpenCodePermissionRules(p, &acc.patch, perm, sourcePath)
	}
	if rawMCP, ok := root["mcp"]; ok {
		for name, server := range convertOpenCodeMCPServers(p, rawMCP) {
			acc.servers[name] = server
		}
	}
	// Agents: V2 `agents`, V1 `agent` and deprecated `mode`.
	for _, key := range []string{"agents", "agent", "mode"} {
		for id, raw := range mapFromAny(root[key]) {
			entry := asStringMap(raw)
			if entry == nil {
				continue
			}
			if _, exists := acc.agentEntries[id]; !exists {
				acc.agentOrder = append(acc.agentOrder, id)
			}
			acc.agentEntries[id] = mergeOpenCodeAgentEntry(acc.agentEntries[id], entry)
		}
	}
	// Commands: V2 `commands`, V1 `command`.
	for _, key := range []string{"commands", "command"} {
		for id, raw := range mapFromAny(root[key]) {
			entry := asStringMap(raw)
			if entry == nil {
				continue
			}
			if _, exists := acc.commandDefs[id]; !exists {
				acc.commandOrder = append(acc.commandOrder, id)
			}
			acc.commandDefs[id] = entry
		}
	}
	if skills := root["skills"]; skills != nil {
		switch value := skills.(type) {
		case string:
			acc.skillPaths = append(acc.skillPaths, value)
		case []any:
			acc.skillPaths = append(acc.skillPaths, stringList(value, false)...)
		case map[string]any:
			// V1: {paths:[...], urls:[...]}
			acc.skillPaths = append(acc.skillPaths, stringList(value["paths"], false)...)
			for _, u := range stringList(value["urls"], false) {
				p.warn("skipped OpenCode skill URL %q: network catalogs are not imported", u)
			}
		}
	}
	if raw, ok := root["instructions"]; ok {
		for _, entry := range stringList(raw, false) {
			if acc.seenInstr[entry] {
				continue
			}
			acc.seenInstr[entry] = true
			acc.instructions = append(acc.instructions, entry)
		}
	}
}

func mergeOpenCodeAgentEntry(base, overlay map[string]any) map[string]any {
	if base == nil {
		out := make(map[string]any, len(overlay))
		for k, v := range overlay {
			out[k] = v
		}
		return out
	}
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		if k == "permissions" {
			baseList := asAnySlice(out[k])
			overlayList := asAnySlice(v)
			if len(baseList) > 0 || len(overlayList) > 0 {
				out[k] = append(append([]any{}, baseList...), overlayList...)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func (acc *openCodeConfigAccumulator) finish(p *planner, destSanRoot, baseDir, projectRoot string) {
	for _, id := range acc.agentOrder {
		entry := acc.agentEntries[id]
		writeOpenCodeAgent(p, id, entry, "", destSanRoot)
	}
	for _, id := range acc.commandOrder {
		entry := acc.commandDefs[id]
		writeOpenCodeCommandEntry(p, id, entry, destSanRoot)
	}
	if len(acc.servers) > 0 {
		p.mergeMCP("opencode", filepath.Join(destSanRoot, "mcp.json"), acc.servers)
	}
	for _, rawPath := range acc.skillPaths {
		rawPath = strings.TrimSpace(rawPath)
		if rawPath == "" {
			continue
		}
		if strings.HasPrefix(rawPath, "http://") || strings.HasPrefix(rawPath, "https://") {
			p.warn("skipped OpenCode skill URL %q: network catalogs are not imported", rawPath)
			continue
		}
		resolved := expandHome(rawPath, p.opts.HomeDir)
		if !filepath.IsAbs(resolved) {
			candidates := []string{
				filepath.Join(p.opts.WorkDir, resolved),
				filepath.Join(projectRoot, resolved),
				filepath.Join(baseDir, resolved),
			}
			found := ""
			for _, candidate := range candidates {
				if existingDir(candidate) || existingFile(candidate) {
					found = candidate
					break
				}
			}
			if found != "" {
				resolved = found
			} else {
				resolved = candidates[0]
			}
		}
		targetRoot := destSanRoot
		if projectRoot != "" && isWithinDir(projectRoot, resolved) {
			targetRoot = filepath.Join(projectRoot, ".san")
		}
		if existingDir(resolved) {
			writeSkillRoot(p, "opencode", resolved, targetRoot)
		} else if existingFile(resolved) && strings.HasSuffix(strings.ToLower(resolved), ".md") {
			id := strings.TrimSuffix(filepath.Base(resolved), filepath.Ext(resolved))
			writeFlatSkill(p, "opencode", resolved, targetRoot, id)
		} else {
			p.warn("skipped OpenCode skill path %q: not found", rawPath)
		}
	}
	for _, instruction := range acc.instructions {
		importOpenCodeInstruction(p, instruction, destSanRoot, baseDir, projectRoot)
	}
	p.mergeSettings("opencode", filepath.Join(destSanRoot, "settings.json"), acc.patch)
}

func importOpenCodeInstruction(p *planner, raw, destSanRoot, baseDir, projectRoot string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		p.warn("skipped OpenCode instruction URL %q: network instructions are not imported", raw)
		return
	}
	resolved := expandHome(raw, p.opts.HomeDir)
	if !filepath.IsAbs(resolved) {
		candidates := []string{
			filepath.Join(p.opts.WorkDir, resolved),
			filepath.Join(projectRoot, resolved),
			filepath.Join(baseDir, resolved),
		}
		found := ""
		for _, candidate := range candidates {
			if existingFileOrGlob(candidate) {
				found = candidate
				break
			}
		}
		if found != "" {
			resolved = found
		} else {
			resolved = candidates[0]
		}
	}
	matches, err := filepath.Glob(resolved)
	if err != nil {
		p.warn("skipped OpenCode instruction %q: %v", raw, err)
		return
	}
	if len(matches) == 0 && existingFile(resolved) {
		matches = []string{resolved}
	}
	if len(matches) == 0 {
		p.warn("skipped OpenCode instruction %q: file not found", raw)
		return
	}
	for i, match := range matches {
		if !existingFile(match) {
			continue
		}
		data, err := osReadFile(match)
		if err != nil {
			p.warn("skipped OpenCode instruction %q: %v", raw, err)
			continue
		}
		base := strings.TrimSuffix(filepath.Base(match), filepath.Ext(match))
		filename := "opencode-instruction-" + sanitizeFilename(base)
		if i > 0 {
			filename += "-" + intString(i)
		}
		targetRoot := destSanRoot
		if projectRoot != "" {
			if rel, err := filepath.Rel(projectRoot, normalizePath(match)); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				targetRoot = filepath.Join(projectRoot, ".san")
			}
		}
		p.addRuleFile("opencode", filepath.Join(targetRoot, "rules"), filename, data)
	}
}

func existingFileOrGlob(path string) bool {
	if existingFile(path) {
		return true
	}
	if matches, err := filepath.Glob(path); err == nil && len(matches) > 0 {
		return true
	}
	return false
}

func openCodeModelID(model string) string {
	model = openCodeModelRef(model)
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	return strings.TrimSpace(model)
}

// openCodeModelRef strips an OpenCode variant suffix (#high) while keeping the
// provider-qualified reference; fields such as subagentModel accept
// "vendor/model" routing while top-level settings.model expects a bare ID.
func openCodeModelRef(model string) string {
	model = strings.TrimSpace(model)
	if i := strings.IndexByte(model, '#'); i >= 0 {
		model = model[:i]
	}
	return strings.TrimSpace(model)
}

func openCodeModelFromValue(v any) string {
	switch x := v.(type) {
	case string:
		model := strings.TrimSpace(x)
		if i := strings.IndexByte(model, '#'); i >= 0 {
			model = model[:i]
		}
		if strings.EqualFold(model, "inherit") {
			return "inherit"
		}
		return model
	case map[string]any:
		model := stringField(x, "model")
		provider := stringField(x, "providerID", "provider_id", "provider")
		if model == "" {
			return ""
		}
		if provider != "" && !strings.Contains(model, "/") {
			return provider + "/" + model
		}
		return model
	}
	return ""
}

func addOpenCodePermissionRules(p *planner, patch *SettingsPatch, raw any, sourcePath string) {
	switch value := raw.(type) {
	case []any:
		for _, item := range value {
			rule := asStringMap(item)
			if rule == nil {
				continue
			}
			applyOpenCodePermission(p, patch, stringField(rule, "action"), stringField(rule, "resource"), stringField(rule, "effect"), sourcePath)
		}
	case map[string]any:
		// V1 permission map: action → effect or action → {resource: effect}.
		for _, action := range sortedKeys(value) {
			switch v := value[action].(type) {
			case string:
				applyOpenCodePermission(p, patch, action, "*", v, sourcePath)
			case map[string]any:
				for _, resource := range sortedKeys(v) {
					if effect, ok := v[resource].(string); ok {
						applyOpenCodePermission(p, patch, action, resource, effect, sourcePath)
					}
				}
			}
		}
	}
}

func applyOpenCodePermission(p *planner, patch *SettingsPatch, action, resource, effect, sourcePath string) {
	action = strings.ToLower(strings.TrimSpace(action))
	effect = strings.ToLower(strings.TrimSpace(effect))
	if action == "" || effect == "" {
		return
	}
	tools := openCodePolicyTools(action)
	if len(tools) == 0 {
		p.warn("skipped OpenCode permission action %q in %s: no direct San tool equivalent", action, sourcePath)
		return
	}
	resource = strings.TrimSpace(resource)
	for _, tool := range tools {
		rule := tool
		if resource != "" && resource != "*" {
			rule = tool + "(" + resource + ")"
		}
		switch effect {
		case "allow":
			patch.Allow = appendUnique(patch.Allow, rule)
		case "ask":
			patch.Ask = appendUnique(patch.Ask, rule)
		case "deny":
			// In San, a write deny on OpenCode edit maps to all three edit tools.
			patch.Deny = appendUnique(patch.Deny, rule)
		default:
			p.warn("skipped OpenCode permission effect %q in %s", effect, sourcePath)
		}
	}
}

func appendUnique(list []string, value string) []string {
	for _, item := range list {
		if item == value {
			return list
		}
	}
	return append(list, value)
}

func rewriteOpenCodeEnv(s string) string {
	return openCodeEnvRe.ReplaceAllString(s, "${$1}")
}

func convertOpenCodeMCPServers(p *planner, raw any) map[string]MCPServer {
	root := asStringMap(raw)
	if root == nil {
		return nil
	}
	serversMap := root
	if nested, ok := root["servers"]; ok {
		if m := asStringMap(nested); m != nil {
			serversMap = m
		}
	}
	out := map[string]MCPServer{}
	for _, name := range sortedKeys(serversMap) {
		if name == "timeout" || name == "servers" {
			continue
		}
		entry := asStringMap(serversMap[name])
		if entry == nil {
			continue
		}
		if disabled, ok := boolField(entry, "disabled"); ok && disabled {
			p.warn("skipped disabled OpenCode MCP server %q", name)
			continue
		}
		if enabled, ok := boolField(entry, "enabled"); ok && !enabled {
			p.warn("skipped disabled OpenCode MCP server %q", name)
			continue
		}
		typ := strings.ToLower(stringField(entry, "type"))
		var server MCPServer
		switch typ {
		case "", "local", "stdio":
			cmd := openCodeCommand(entry["command"])
			if len(cmd) == 0 {
				p.warn("skipped OpenCode MCP server %q: missing command", name)
				continue
			}
			args := append([]string(nil), cmd[1:]...)
			for i := range args {
				args[i] = rewriteOpenCodeEnv(args[i])
			}
			server = MCPServer{
				Type:    "stdio",
				Command: rewriteOpenCodeEnv(cmd[0]),
				Args:    args,
				Env:     stringMapRaw(entry["environment"]),
			}
			if server.Env == nil {
				server.Env = stringMapRaw(entry["env"])
			}
			for k, v := range server.Env {
				server.Env[k] = rewriteOpenCodeEnv(v)
			}
			if stringField(entry, "cwd") != "" {
				p.warn("OpenCode MCP server %q sets cwd; San runs MCP servers from the workspace directory", name)
			}
		case "remote", "http", "sse", "streamable-http":
			url := rewriteOpenCodeEnv(stringField(entry, "url"))
			if url == "" {
				p.warn("skipped OpenCode MCP server %q: missing url", name)
				continue
			}
			serverType := "http"
			if typ == "sse" {
				serverType = "sse"
			}
			server = MCPServer{
				Type:    serverType,
				URL:     url,
				Headers: stringMapRaw(entry["headers"]),
			}
			for k, v := range server.Headers {
				server.Headers[k] = rewriteOpenCodeEnv(v)
			}
		default:
			p.warn("skipped OpenCode MCP server %q: transport %q is not supported by San", name, typ)
			continue
		}
		out[name] = server
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func openCodeCommand(v any) []string {
	switch x := v.(type) {
	case []any:
		return stringList(x, false)
	case []string:
		return append([]string(nil), x...)
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return []string{strings.TrimSpace(x)}
	}
	return nil
}

func writeOpenCodeAgentsDir(p *planner, srcDir, destSanRoot string) {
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
		rel, _ := filepath.Rel(srcDir, path)
		id, _ := splitCommandPath(rel)
		if explicit := sanitizeName(stringField(fields, "name")); explicit != "" {
			id = explicit
		}
		writeOpenCodeAgent(p, id, fields, body, destSanRoot)
		return nil
	})
}

func writeOpenCodeAgent(p *planner, id string, fields map[string]any, body, destSanRoot string) {
	name := sanitizeName(stringField(fields, "name"))
	if name == "" {
		name = sanitizeName(id)
	}
	if name == "" {
		return
	}
	if disabled, ok := boolField(fields, "disabled", "disable"); ok && disabled {
		p.warn("skipped disabled OpenCode agent %q", id)
		return
	}
	if hidden, ok := boolField(fields, "hidden"); ok && hidden {
		// Hidden agents are not visible in OpenCode's own listings; keep them
		// available only when explicitly imported from a file? Skipping avoids
		// resurrecting maintenance agents such as title/compaction.
		p.warn("skipped hidden OpenCode agent %q", id)
		return
	}
	if body == "" {
		body = stringField(fields, "system", "prompt")
	}
	model := openCodeModelFromValue(fields["model"])
	if model == "inherit" {
		model = ""
	}
	mode, denyTools, allowTools := openCodeAgentPolicy(fields)
	front := sanitizedAgentFrontmatter{
		Name:        name,
		Description: stringField(fields, "description"),
		Color:       stringField(fields, "color"),
		Model:       model,
		Mode:        mode,
		AllowTools:  allowTools,
		DenyTools:   denyTools,
		MaxSteps:    intField(fields, "steps", "maxSteps", "max_steps"),
	}
	writeAgentFile(p, "opencode", destSanRoot, name, front, body)
}

func openCodeAgentPolicy(fields map[string]any) (mode string, denyTools, allowTools []string) {
	effective := map[string]string{}
	var rawPerm any
	if v := fields["permissions"]; v != nil {
		rawPerm = v
	} else if v := fields["permission"]; v != nil {
		rawPerm = v
	}
	apply := func(action, resource, effect string) {
		action = strings.ToLower(strings.TrimSpace(action))
		effect = strings.ToLower(strings.TrimSpace(effect))
		if action == "" || effect == "" {
			return
		}
		if strings.HasPrefix(action, "external_directory") {
			return
		}
		if resource == "" || resource == "*" {
			effective[action] = effect
		}
		if effect == "deny" || effect == "ask" {
			for _, tool := range openCodePolicyTools(action) {
				rule := tool
				if resource != "" && resource != "*" {
					rule = tool + "(" + resource + ")"
				}
				denyTools = appendUnique(denyTools, rule)
			}
		}
	}
	switch value := rawPerm.(type) {
	case []any:
		for _, item := range value {
			rule := asStringMap(item)
			if rule == nil {
				continue
			}
			apply(stringField(rule, "action"), stringField(rule, "resource"), stringField(rule, "effect"))
		}
	case map[string]any:
		for _, action := range sortedKeys(value) {
			switch v := value[action].(type) {
			case string:
				apply(action, "*", v)
			case map[string]any:
				for _, resource := range sortedKeys(v) {
					if effect, ok := v[resource].(string); ok {
						apply(action, resource, effect)
					}
				}
			}
		}
	}
	// V1 tools map: {edit: false, bash: true, ...}.
	if tools := mapFromAny(fields["tools"]); tools != nil {
		for _, tool := range sortedKeys(tools) {
			if allowed, ok := tools[tool].(bool); ok {
				effect := "allow"
				if !allowed {
					effect = "deny"
				}
				apply(tool, "*", effect)
			}
		}
	}
	editEffect := effective["edit"]
	if editEffect == "" {
		editEffect = effective["write"]
	}
	shellEffect := effective["shell"]
	if shellEffect == "" {
		shellEffect = effective["bash"]
	}
	switch {
	case editEffect == "deny" || editEffect == "ask":
		mode = "explore"
	case editEffect == "allow" && shellEffect == "allow":
		mode = "bypassPermissions"
	case editEffect == "allow":
		mode = "acceptEdits"
	default:
		mode = "default"
	}
	return mode, denyTools, allowTools
}

func openCodePolicyTools(action string) []string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "shell", "bash":
		return []string{"Bash"}
	case "edit", "write", "patch":
		return []string{"Edit", "Write", "Patch"}
	case "read":
		return []string{"Read"}
	case "webfetch":
		return []string{"WebFetch"}
	case "websearch":
		return []string{"WebSearch"}
	case "subagent", "agent", "task":
		return []string{"Agent"}
	case "skill":
		return []string{"Skill"}
	case "question", "askuserquestion":
		return []string{"AskUserQuestion"}
	case "lsp":
		return []string{"LSP"}
	case "powershell":
		return []string{"PowerShell"}
	case "sendmessage":
		return []string{"SendMessage"}
	case "cron":
		return []string{"Cron"}
	default:
		// OpenCode actions without a San equivalent (list, grep, glob,
		// todowrite, external_directory, ...) are skipped with a warning by
		// the settings importer rather than turning into bogus tool rules.
		return nil
	}
}

func warnOpenCodeCommandUnsupported(p *planner, label, body string, entry map[string]any) {
	if strings.Contains(body, "!`") {
		p.warn("OpenCode command %q uses !`...` shell interpolation; San commands do not execute embedded shell blocks", label)
	}
	if entry == nil {
		return
	}
	for _, key := range []string{"agent", "model"} {
		if stringField(entry, key) != "" {
			p.warn("OpenCode command %q sets %q, which San commands cannot bind; review the converted prompt", label, key)
		}
	}
	if subtask, ok := boolField(entry, "subtask"); ok && subtask {
		p.warn("OpenCode command %q runs as a subtask; San commands run in the main session", label)
	}
}

func writeOpenCodeCommandEntry(p *planner, id string, entry map[string]any, destSanRoot string) {
	template := stringField(entry, "template")
	if template == "" {
		// V2 command entries require template; file-based commands are handled
		// separately.
		p.warn("skipped OpenCode command %q: missing template", id)
		return
	}
	name, namespace := splitCommandPath(id)
	if explicit := sanitizeName(stringField(entry, "name")); explicit != "" {
		name = explicit
	}
	warnOpenCodeCommandUnsupported(p, id, template, entry)
	writeCommandFile(p, "opencode", destSanRoot, name, namespace, stringField(entry, "description"), "", []byte(template))
}

func isWithinDir(root, path string) bool {
	root = canonicalPath(root)
	path = canonicalPath(path)
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." && !filepath.IsAbs(rel))
}
