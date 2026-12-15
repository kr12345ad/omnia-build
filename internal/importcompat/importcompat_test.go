package importcompat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func realTempDir(t *testing.T) string {
	t.Helper()
	return canonicalPath(t.TempDir())
}

func writeTestFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func frontmatterFields(t *testing.T, path string) (map[string]any, string) {
	t.Helper()
	fields, body, err := parseFrontmatter([]byte(readTestFile(t, path)))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return fields, body
}

func TestPlanClaudeImportAllAssets(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	claude := filepath.Join(home, ".claude")
	writeTestFile(t, filepath.Join(claude, "CLAUDE.md"), "Global Claude instructions", 0o644)
	writeTestFile(t, filepath.Join(claude, "rules", "style.md"), "# Style\nUse gofmt.", 0o644)
	writeTestFile(t, filepath.Join(claude, "agents", "reviewer.md"), `---
name: reviewer
description: Reviews code for bugs
tools: Read, Bash
permissionMode: plan
maxTurns: 7
model: sonnet
color: blue
skills: [security-review]
---
Review the code carefully.
`, 0o644)
	writeTestFile(t, filepath.Join(claude, "skills", "my-skill", "SKILL.md"), `---
name: My Skill
description: Does useful things
allowed-tools: Read, Bash
argument-hint: <target>
---
Follow these steps.
`, 0o644)
	writeTestFile(t, filepath.Join(claude, "skills", "my-skill", "scripts", "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	writeTestFile(t, filepath.Join(claude, "commands", "deploy.md"), `---
description: Deploy the app
argument-hint: <env>
---
Deploy $ARGUMENTS now.
`, 0o644)
	writeTestFile(t, filepath.Join(claude, "settings.json"), `{
  "model": "claude-sonnet-4-6",
  "permissions": {
    "allow": ["Bash(npm run *)", "Read(./src/**)"],
    "ask": ["Bash(git push *)"],
    "deny": ["Read(./.env)"],
    "defaultMode": "acceptEdits"
  },
  "env": {"NODE_ENV": "test"},
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [
        {"type": "command", "command": "echo", "args": ["block", "rm -rf"]},
        {"type": "http", "url": "https://example.com/hook", "headers": {"X-Test": "1"}, "timeout": 5}
      ]}
    ],
    "MessageDisplay": [{"hooks": [{"type": "command", "command": "echo hi"}]}]
  }
}`, 0o644)
	writeTestFile(t, filepath.Join(home, ".claude.json"), `{
  "mcpServers": {
    "user-server": {"type": "stdio", "command": "npx", "args": ["-y", "example"], "env": {"KEY": "val"}}
  },
  "projects": {
    "`+project+`": {
      "mcpServers": {
        "local-server": {"type": "http", "url": "https://mcp.example.com/mcp", "headers": {"Authorization": "Bearer token"}}
      }
    }
  }
}`, 0o644)
	writeTestFile(t, filepath.Join(project, "CLAUDE.md"), "Project Claude instructions", 0o644)
	writeTestFile(t, filepath.Join(project, ".claude", "settings.local.json"), `{"permissions":{"allow":["Write(./tmp/*)"]},"env":{"LOCAL_ONLY":"yes"}}`, 0o644)
	writeTestFile(t, filepath.Join(project, ".claude", "agents", "local-agent.md"), `---
name: local-agent
description: Local helper
tools: [Read, Edit]
permissionMode: acceptEdits
---
Help locally.
`, 0o644)
	writeTestFile(t, filepath.Join(project, ".mcp.json"), `{
  "mcpServers": {
    "project-stdio": {"type": "stdio", "command": "${CLAUDE_PROJECT_DIR}/bin/server", "args": ["--root", "${CLAUDE_PROJECT_DIR:-.}"], "env": {"TOKEN": "${TOKEN}"}},
    "project-http": {"type": "streamable-http", "url": "https://mcp.example.com/v2"}
  }
}`, 0o644)

	plan, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}

	// Global instructions become user AGENTS.md; project CLAUDE.md becomes project AGENTS.md.
	if got := readTestFile(t, filepath.Join(home, ".san", "AGENTS.md")); !strings.Contains(got, "Global Claude instructions") {
		t.Fatalf("user AGENTS.md = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, "AGENTS.md")); !strings.Contains(got, "Project Claude instructions") {
		t.Fatalf("project AGENTS.md = %q", got)
	}
	if got := readTestFile(t, filepath.Join(home, ".san", "rules", "style.md")); !strings.Contains(got, "Use gofmt") {
		t.Fatalf("rule = %q", got)
	}

	agentPath := filepath.Join(home, ".san", "agents", "reviewer.md")
	fields, body := frontmatterFields(t, agentPath)
	if fields["name"] != "reviewer" || fields["description"] != "Reviews code for bugs" {
		t.Fatalf("agent frontmatter = %#v", fields)
	}
	if fields["mode"] != "explore" {
		t.Fatalf("plan mode should map to explore, got %v", fields["mode"])
	}
	if fields["max-steps"] != 7 || fields["model"] != "sonnet" {
		t.Fatalf("agent fields = %#v", fields)
	}
	allow, _ := fields["allow_tools"].([]any)
	if len(allow) != 2 || allow[0] != "Read" || allow[1] != "Bash" {
		t.Fatalf("allow_tools = %#v", fields["allow_tools"])
	}
	if !strings.Contains(body, "Review the code carefully") {
		t.Fatalf("agent body = %q", body)
	}
	localFields, _ := frontmatterFields(t, filepath.Join(project, ".san", "agents", "local-agent.md"))
	if localFields["mode"] != "acceptEdits" {
		t.Fatalf("local agent mode = %v", localFields["mode"])
	}

	skillPath := filepath.Join(home, ".san", "skills", "my-skill", "SKILL.md")
	skillFields, skillBody := frontmatterFields(t, skillPath)
	if skillFields["name"] != "my-skill" || skillFields["description"] != "Does useful things" {
		t.Fatalf("skill frontmatter = %#v", skillFields)
	}
	if !strings.Contains(skillBody, "Follow these steps") {
		t.Fatalf("skill body = %q", skillBody)
	}
	scriptInfo, err := os.Stat(filepath.Join(home, ".san", "skills", "my-skill", "scripts", "run.sh"))
	if err != nil || scriptInfo.Mode().Perm()&0o111 == 0 {
		t.Fatalf("skill support script missing or not executable: %v %v", scriptInfo, err)
	}

	cmdFields, cmdBody := frontmatterFields(t, filepath.Join(home, ".san", "commands", "deploy.md"))
	if cmdFields["name"] != "deploy" || cmdFields["description"] != "Deploy the app" || cmdFields["argument-hint"] != "<env>" {
		t.Fatalf("command frontmatter = %#v", cmdFields)
	}
	if !strings.Contains(cmdBody, "Deploy $ARGUMENTS now.") {
		t.Fatalf("command body = %q", cmdBody)
	}

	// Settings merge: user and project local.
	var userSettings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "settings.json"))), &userSettings); err != nil {
		t.Fatal(err)
	}
	perms := mapFromAny(userSettings["permissions"])
	if mapFromAny(perms)["defaultMode"] != "auto-accept" {
		t.Fatalf("user defaultMode = %v", perms["defaultMode"])
	}
	if len(asAnySlice(perms["allow"])) != 2 || len(asAnySlice(perms["ask"])) != 1 || len(asAnySlice(perms["deny"])) != 1 {
		t.Fatalf("permission arrays = %#v", perms)
	}
	if userSettings["model"] != "claude-sonnet-4-6" || mapFromAny(userSettings["env"])["NODE_ENV"] != "test" {
		t.Fatalf("user settings = %#v", userSettings)
	}
	hooks := mapFromAny(userSettings["hooks"])
	pre := asAnySlice(hooks["PreToolUse"])
	if len(pre) != 1 {
		t.Fatalf("PreToolUse hooks = %#v", pre)
	}
	handlers := asAnySlice(mapFromAny(pre[0])["hooks"])
	if len(handlers) != 2 {
		t.Fatalf("hook handlers = %#v", handlers)
	}
	commandHandler := mapFromAny(handlers[0])
	if commandHandler["type"] != "command" || !strings.Contains(commandHandler["command"].(string), "echo") || !strings.Contains(commandHandler["command"].(string), "rm -rf") {
		t.Fatalf("command hook = %#v", commandHandler)
	}
	if _, ok := hooks["MessageDisplay"]; ok {
		t.Fatalf("unsupported hook event imported: %#v", hooks)
	}
	foundWarning := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "MessageDisplay") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("missing unsupported hook warning: %v", plan.Warnings)
	}
	var localSettings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "settings.local.json"))), &localSettings); err != nil {
		t.Fatal(err)
	}
	if mapFromAny(localSettings["env"])["LOCAL_ONLY"] != "yes" {
		t.Fatalf("local settings = %#v", localSettings)
	}
	if len(asAnySlice(mapFromAny(localSettings["permissions"])["allow"])) != 1 {
		t.Fatalf("local permissions = %#v", localSettings["permissions"])
	}

	// MCP servers in user, project, and local files.
	var userMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "mcp.json"))), &userMCP); err != nil {
		t.Fatal(err)
	}
	userServers := mapFromAny(userMCP["mcpServers"])
	if mapFromAny(userServers["user-server"])["command"] != "npx" {
		t.Fatalf("user mcp = %#v", userServers)
	}
	var localMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "mcp.local.json"))), &localMCP); err != nil {
		t.Fatal(err)
	}
	if mapFromAny(mapFromAny(localMCP["mcpServers"])["local-server"])["type"] != "http" {
		t.Fatalf("local mcp = %#v", localMCP)
	}
	var projectMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "mcp.json"))), &projectMCP); err != nil {
		t.Fatal(err)
	}
	projectServers := mapFromAny(projectMCP["mcpServers"])
	stdioServer := mapFromAny(projectServers["project-stdio"])
	if stdioServer["command"] != filepath.Join(project, "bin/server") {
		t.Fatalf("project stdio command = %#v", stdioServer)
	}
	args := stringList(stdioServer["args"], false)
	if len(args) != 2 || args[1] != project {
		t.Fatalf("project stdio args = %#v", args)
	}
	if mapFromAny(projectServers["project-http"])["type"] != "http" {
		t.Fatalf("project http = %#v", projectServers["project-http"])
	}

	// Re-running plans no writes (idempotent).
	again, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Writes) != 0 {
		t.Fatalf("second import planned %d writes:\n%s", len(again.Writes), again.Summary())
	}

	// Existing differing file is skipped unless Force is set.
	if err := os.WriteFile(agentPath, []byte("custom local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conflict, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(conflict.Writes) != 0 {
		t.Fatalf("conflict should skip differing agent, got writes %+v", conflict.Writes)
	}
	if got := readTestFile(t, agentPath); got != "custom local edit\n" {
		t.Fatalf("existing agent was overwritten: %q", got)
	}
	forced, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := forced.Apply(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readTestFile(t, agentPath), "name: reviewer") {
		t.Fatalf("force did not replace agent")
	}
}

func TestPlanCodexImportAllAssets(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	codex := filepath.Join(home, ".codex")
	writeTestFile(t, filepath.Join(codex, "AGENTS.override.md"), "Global override instructions", 0o644)
	writeTestFile(t, filepath.Join(codex, "AGENTS.md"), "Should be ignored because override exists", 0o644)
	writeTestFile(t, filepath.Join(codex, "config.toml"), `
model = "gpt-6.2-sol"
approval_policy = "on-request"
sandbox_mode = "workspace-write"
developer_instructions = "Prefer small commits."

[shell_environment_policy.set]
CODEX_ENV = "from-config"

[agents]
default_subagent_model = "gpt-6-luna"

[mcp_servers.docs]
command = "npx"
args = ["-y", "docs-mcp"]
env = { API_KEY = "local-value" }
env_vars = ["EXTRA_TOKEN"]

[mcp_servers.remote]
url = "https://mcp.example.com/mcp"
bearer_token_env_var = "REMOTE_TOKEN"
http_headers = { "X-Static" = "1" }
env_http_headers = { "X-Dynamic" = "DYNAMIC_ENV" }

[[hooks.PreToolUse]]
matcher = "^apply_patch$"

[[hooks.PreToolUse.hooks]]
type = "command"
command = "python3 $CODEX_HOME/hooks/check.py"
timeout = 5
`, 0o644)
	writeTestFile(t, filepath.Join(codex, "hooks.json"), `{
  "hooks": {
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [
        {"type": "command", "command": "echo post"},
        {"type": "mcp_tool", "server": "docs", "tool": "scan"}
      ]}
    ]
  }
}`, 0o644)
	writeTestFile(t, filepath.Join(codex, "agents", "reviewer.toml"), `
name = "reviewer"
description = "Reviews diffs"
developer_instructions = """
Review carefully.
Do not edit.
"""
model = "gpt-6.2-sol"
model_reasoning_effort = "high"

[features]
shell_tool = false
`, 0o644)
	writeTestFile(t, filepath.Join(codex, "prompts", "draftpr.md"), `---
description: Prep a draft PR
argument-hint: [FILES=<paths>]
---
Open a draft PR for $ARGUMENTS with $1.
`, 0o644)
	writeTestFile(t, filepath.Join(home, ".agents", "skills", "global-skill", "SKILL.md"), `---
name: global-skill
description: Global skill
---
Global skill body.
`, 0o644)
	writeTestFile(t, filepath.Join(codex, "rules", "default.rules"), `
prefix_rule(
    pattern = ["git", "push"],
    decision = "prompt",
    justification = "Ask before pushing",
)
prefix_rule(
    pattern = [["rm", "del"], "-rf"],
    decision = "forbidden",
)
`, 0o644)
	writeTestFile(t, filepath.Join(project, ".codex", "config.toml"), `
project_doc_fallback_filenames = ["CLAUDE.md"]

[mcp_servers.local]
command = "local-mcp"
args = ["--stdio"]
`, 0o644)
	writeTestFile(t, filepath.Join(project, "CLAUDE.md"), "Fallback project docs", 0o644)
	writeTestFile(t, filepath.Join(project, ".codex", "agents", "local.toml"), `
name = "local-agent"
description = "Local codex agent"
developer_instructions = "Work locally."
`, 0o644)
	writeTestFile(t, filepath.Join(project, ".agents", "skills", "release", "SKILL.md"), `---
name: release
description: Release helper
---
Release steps.
`, 0o644)

	plan, err := PlanImport(Options{Source: SourceCodex, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}

	if got := readTestFile(t, filepath.Join(home, ".san", "AGENTS.md")); !strings.Contains(got, "Global override instructions") || strings.Contains(got, "Should be ignored") {
		t.Fatalf("user AGENTS.md = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, "AGENTS.md")); !strings.Contains(got, "Fallback project docs") {
		t.Fatalf("fallback AGENTS.md = %q", got)
	}
	if got := readTestFile(t, filepath.Join(home, ".san", "rules", "codex-developer-instructions.md")); !strings.Contains(got, "Prefer small commits") {
		t.Fatalf("developer instructions rule = %q", got)
	}

	agentPath := filepath.Join(home, ".san", "agents", "reviewer.md")
	fields, body := frontmatterFields(t, agentPath)
	if fields["name"] != "reviewer" || fields["description"] != "Reviews diffs" || fields["model"] != "gpt-6.2-sol" {
		t.Fatalf("agent frontmatter = %#v", fields)
	}
	deny := stringList(fields["deny_tools"], false)
	if len(deny) != 1 || deny[0] != "Bash" {
		t.Fatalf("deny_tools = %#v", fields["deny_tools"])
	}
	if !strings.Contains(body, "Review carefully") {
		t.Fatalf("agent body = %q", body)
	}
	if _, err := os.Stat(filepath.Join(project, ".san", "agents", "local-agent.md")); err != nil {
		t.Fatalf("project codex agent missing: %v", err)
	}
	if got := readTestFile(t, filepath.Join(home, ".san", "skills", "global-skill", "SKILL.md")); !strings.Contains(got, "Global skill body") {
		t.Fatalf("global skill = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, ".san", "skills", "release", "SKILL.md")); !strings.Contains(got, "Release steps") {
		t.Fatalf("project skill = %q", got)
	}

	cmdFields, cmdBody := frontmatterFields(t, filepath.Join(home, ".san", "commands", "draftpr.md"))
	if cmdFields["description"] != "Prep a draft PR" || cmdFields["argument-hint"] != "[FILES=<paths>]" {
		t.Fatalf("prompt frontmatter = %#v", cmdFields)
	}
	if !strings.Contains(cmdBody, "$ARGUMENTS") || !strings.Contains(cmdBody, "$1") {
		t.Fatalf("prompt body changed: %q", cmdBody)
	}

	var settings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "settings.json"))), &settings); err != nil {
		t.Fatal(err)
	}
	if settings["model"] != "gpt-6.2-sol" || settings["subagentModel"] != "gpt-6-luna" {
		t.Fatalf("model settings = %#v", settings)
	}
	if mapFromAny(settings["permissions"])["defaultMode"] != "auto-accept" {
		t.Fatalf("mode = %#v", settings["permissions"])
	}
	if mapFromAny(settings["env"])["CODEX_ENV"] != "from-config" {
		t.Fatalf("env = %#v", settings["env"])
	}
	hooks := mapFromAny(settings["hooks"])
	pre := asAnySlice(hooks["PreToolUse"])
	if len(pre) != 1 {
		t.Fatalf("PreToolUse = %#v", pre)
	}
	preMap := asAnyMap(pre[0])
	if preMap["matcher"] != "^Patch$" {
		t.Fatalf("matcher = %#v", preMap["matcher"])
	}
	handler := asAnyMap(asAnySlice(preMap["hooks"])[0])
	if !strings.Contains(handler["command"].(string), filepath.Join(codex, "hooks", "check.py")) {
		t.Fatalf("hook command = %#v", handler["command"])
	}
	post := asAnySlice(hooks["PostToolUse"])
	if len(post) != 1 {
		t.Fatalf("PostToolUse = %#v", post)
	}
	postHandlers := asAnySlice(asAnyMap(post[0])["hooks"])
	if len(postHandlers) != 1 || !strings.Contains(asAnyMap(postHandlers[0])["command"].(string), "echo post") {
		t.Fatalf("PostToolUse handlers = %#v", postHandlers)
	}
	// Rules merged into settings permissions.
	perms := mapFromAny(settings["permissions"])
	askRules := stringList(perms["ask"], false)
	denyRules := stringList(perms["deny"], false)
	if !containsString(askRules, "Bash(git push *)") || !containsString(askRules, "Bash(git push)") {
		t.Fatalf("ask rules = %#v", askRules)
	}
	if !containsString(denyRules, "Bash(rm -rf *)") && !containsString(denyRules, "Bash(del -rf *)") {
		t.Fatalf("deny rules = %#v", denyRules)
	}

	// MCP conversion.
	var userMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "mcp.json"))), &userMCP); err != nil {
		t.Fatal(err)
	}
	servers := mapFromAny(userMCP["mcpServers"])
	docs := mapFromAny(servers["docs"])
	if docs["command"] != "npx" || mapFromAny(docs["env"])["API_KEY"] != "local-value" || mapFromAny(docs["env"])["EXTRA_TOKEN"] != "${EXTRA_TOKEN}" {
		t.Fatalf("docs server = %#v", docs)
	}
	remote := mapFromAny(servers["remote"])
	headers := mapFromAny(remote["headers"])
	if remote["url"] != "https://mcp.example.com/mcp" || headers["Authorization"] != "Bearer ${REMOTE_TOKEN}" || headers["X-Dynamic"] != "${DYNAMIC_ENV}" || headers["X-Static"] != "1" {
		t.Fatalf("remote server = %#v", remote)
	}
	var projectMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "mcp.json"))), &projectMCP); err != nil {
		t.Fatal(err)
	}
	if mapFromAny(mapFromAny(projectMCP["mcpServers"])["local"])["command"] != "local-mcp" {
		t.Fatalf("project mcp = %#v", projectMCP)
	}
	foundUnsupported := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "mcp_tool") {
			foundUnsupported = true
		}
	}
	if !foundUnsupported {
		t.Fatalf("missing unsupported mcp_tool hook warning: %v", plan.Warnings)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func asAnyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func TestPlanOpenCodeImportAllAssets(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	configDir := filepath.Join(home, ".config", "opencode")
	writeTestFile(t, filepath.Join(configDir, "opencode.jsonc"), `{
  // OpenCode comments and trailing commas should parse.
  "model": "anthropic/claude-sonnet-5-5#high",
  "small_model": "openai/gpt-6-luna",
  "permissions": [
    { "action": "shell", "resource": "*", "effect": "ask" },
    { "action": "edit", "resource": "*", "effect": "allow" },
    { "action": "read", "resource": ".env", "effect": "deny" },
  ],
  "mcp": {
    "servers": {
      "docs": {
        "type": "local",
        "command": ["npx", "-y", "docs-mcp", "{env:MCP_KEY}"],
        "environment": { "MCP_KEY": "{env:MCP_KEY}" },
      },
      "remote": {
        "type": "remote",
        "url": "https://mcp.example.com/mcp",
        "headers": { "Authorization": "Bearer {env:MCP_KEY}" },
      },
      "off": { "type": "local", "command": ["echo"], "disabled": true },
    },
  },
  "agents": {
    "reviewer": {
      "description": "Reviews changes",
      "mode": "subagent",
      "model": "anthropic/claude-sonnet-5-5#high",
      "steps": 9,
      "permissions": [
        { "action": "edit", "resource": "*", "effect": "deny" },
        { "action": "shell", "resource": "*", "effect": "deny" },
      ],
      "system": "Review only. Do not edit.",
    },
  },
  "commands": {
    "review": { "description": "Review changes", "template": "Review $ARGUMENTS for bugs." },
    "team/audit": { "description": "Audit team", "template": "Audit $1." },
  },
  "instructions": ["./docs/guide.md", "missing.md", "https://example.com/i.md"],
  "skills": ["./team-skills", "./direct-skill"],
}`, 0o644)
	writeTestFile(t, filepath.Join(configDir, "AGENTS.md"), "OpenCode global instructions", 0o644)
	writeTestFile(t, filepath.Join(configDir, "agents", "explorer.md"), `---
description: Explore code
mode: subagent
model: openai/gpt-6-luna
---
Explore the repo.
`, 0o644)
	writeTestFile(t, filepath.Join(configDir, "commands", "ship.md"), `---
description: Ship the release
---
Ship $ARGUMENTS.
`, 0o644)
	writeTestFile(t, filepath.Join(configDir, "skills", "git-release", "SKILL.md"), `---
name: Git Release
description: Release helper
metadata:
  opencode/autoinvoke: false
---
Release body.
`, 0o644)
	writeTestFile(t, filepath.Join(project, "docs", "guide.md"), "Project guide instructions.", 0o644)
	writeTestFile(t, filepath.Join(project, "team-skills", "review", "SKILL.md"), `---
name: team-review
description: Team review skill
---
Team review body.
`, 0o644)
	writeTestFile(t, filepath.Join(project, "direct-skill", "SKILL.md"), `---
name: Direct Skill
description: Configured directly
---
Direct skill body.
`, 0o644)
	writeTestFile(t, filepath.Join(project, "direct-skill", "references", "notes.md"), "Direct support notes.", 0o644)
	writeTestFile(t, filepath.Join(project, "opencode.jsonc"), `{
  "model": "openai/gpt-6.2-sol",
  "mcp": {
    "legacy": {
      "type": "local",
      "command": ["legacy-mcp"],
      "environment": { "LEGACY": "1" },
    }
  },
  "agent": {
    "legacy-agent": { "description": "Legacy", "mode": "subagent", "prompt": "Legacy prompt" }
  }
}`, 0o644)
	writeTestFile(t, filepath.Join(project, ".opencode", "agents", "local.md"), `---
description: Local agent
mode: subagent
permissions:
  - action: edit
    resource: "*"
    effect: allow
  - action: shell
    resource: "*"
    effect: allow
---
Edit things.
`, 0o644)
	writeTestFile(t, filepath.Join(project, "CLAUDE.md"), "OpenCode fallback project instructions", 0o644)

	plan, err := PlanImport(Options{Source: SourceOpenCode, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}

	if got := readTestFile(t, filepath.Join(home, ".san", "AGENTS.md")); !strings.Contains(got, "OpenCode global instructions") {
		t.Fatalf("user instructions = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, "AGENTS.md")); !strings.Contains(got, "OpenCode fallback project instructions") {
		t.Fatalf("fallback instructions = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, ".san", "rules", "opencode-instruction-guide.md")); !strings.Contains(got, "Project guide instructions") {
		t.Fatalf("config instruction rule = %q", got)
	}
	if _, err := os.Stat(filepath.Join(project, ".san", "rules", "missing.md")); !os.IsNotExist(err) {
		t.Fatalf("missing instruction should not be imported")
	}

	// Agents from config and files.
	reviewerFields, reviewerBody := frontmatterFields(t, filepath.Join(home, ".san", "agents", "reviewer.md"))
	if reviewerFields["description"] != "Reviews changes" || reviewerFields["model"] != "anthropic/claude-sonnet-5-5" || reviewerFields["max-steps"] != 9 {
		t.Fatalf("reviewer frontmatter = %#v", reviewerFields)
	}
	if reviewerFields["mode"] != "explore" {
		t.Fatalf("reviewer mode = %v", reviewerFields["mode"])
	}
	if !strings.Contains(reviewerBody, "Review only") {
		t.Fatalf("reviewer body = %q", reviewerBody)
	}
	explorerFields, _ := frontmatterFields(t, filepath.Join(home, ".san", "agents", "explorer.md"))
	if explorerFields["model"] != "openai/gpt-6-luna" {
		t.Fatalf("explorer fields = %#v", explorerFields)
	}
	localFields, _ := frontmatterFields(t, filepath.Join(project, ".san", "agents", "local.md"))
	if localFields["mode"] != "bypassPermissions" {
		t.Fatalf("local agent mode = %v", localFields["mode"])
	}
	if _, err := os.Stat(filepath.Join(project, ".san", "agents", "legacy-agent.md")); err != nil {
		t.Fatalf("legacy config agent missing: %v", err)
	}

	// Commands from files and JSON config.
	if _, err := os.Stat(filepath.Join(home, ".san", "commands", "ship.md")); err != nil {
		t.Fatalf("file command missing: %v", err)
	}
	reviewCmdFields, reviewCmdBody := frontmatterFields(t, filepath.Join(home, ".san", "commands", "review.md"))
	if reviewCmdFields["description"] != "Review changes" || !strings.Contains(reviewCmdBody, "Review $ARGUMENTS for bugs.") {
		t.Fatalf("config command = %#v / %q", reviewCmdFields, reviewCmdBody)
	}
	auditFields, _ := frontmatterFields(t, filepath.Join(home, ".san", "commands", "team-audit.md"))
	if auditFields["name"] != "audit" || auditFields["namespace"] != "team" {
		t.Fatalf("namespaced command = %#v", auditFields)
	}

	// Skills from config dir and config skills path; frontmatter name normalized to path ID.
	skillFields, _ := frontmatterFields(t, filepath.Join(home, ".san", "skills", "git-release", "SKILL.md"))
	if skillFields["name"] != "git-release" {
		t.Fatalf("skill name = %v", skillFields["name"])
	}
	if _, err := os.Stat(filepath.Join(project, ".san", "skills", "review", "SKILL.md")); err != nil {
		t.Fatalf("configured skill path missing: %v", err)
	}
	if got := readTestFile(t, filepath.Join(project, ".san", "skills", "direct-skill", "SKILL.md")); !strings.Contains(got, "Direct skill body") {
		t.Fatalf("direct skill dir = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, ".san", "skills", "direct-skill", "references", "notes.md")); got != "Direct support notes." {
		t.Fatalf("direct skill resource = %q", got)
	}

	// Settings from user and project configs.
	var userSettings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "settings.json"))), &userSettings); err != nil {
		t.Fatal(err)
	}
	if userSettings["model"] != "claude-sonnet-5-5" || userSettings["subagentModel"] != "openai/gpt-6-luna" {
		t.Fatalf("user model settings = %#v", userSettings)
	}
	perms := mapFromAny(userSettings["permissions"])
	if !containsString(stringList(perms["ask"], false), "Bash") || !containsString(stringList(perms["allow"], false), "Edit") || !containsString(stringList(perms["deny"], false), "Read(.env)") {
		t.Fatalf("user permissions = %#v", perms)
	}
	var projectSettings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "settings.json"))), &projectSettings); err != nil {
		t.Fatal(err)
	}
	if projectSettings["model"] != "gpt-6.2-sol" {
		t.Fatalf("project model = %#v", projectSettings["model"])
	}

	// MCP conversion for both config scopes.
	var userMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "mcp.json"))), &userMCP); err != nil {
		t.Fatal(err)
	}
	servers := mapFromAny(userMCP["mcpServers"])
	docs := mapFromAny(servers["docs"])
	if docs["command"] != "npx" || mapFromAny(docs["env"])["MCP_KEY"] != "${MCP_KEY}" {
		t.Fatalf("docs MCP = %#v", docs)
	}
	if args := stringList(docs["args"], false); len(args) != 3 || args[2] != "${MCP_KEY}" {
		t.Fatalf("docs MCP args = %#v", docs["args"])
	}
	remote := mapFromAny(servers["remote"])
	if remote["type"] != "http" || mapFromAny(remote["headers"])["Authorization"] != "Bearer ${MCP_KEY}" {
		t.Fatalf("remote MCP = %#v", remote)
	}
	if _, exists := servers["off"]; exists {
		t.Fatalf("disabled MCP imported: %#v", servers)
	}
	var projectMCP map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(project, ".san", "mcp.json"))), &projectMCP); err != nil {
		t.Fatal(err)
	}
	if mapFromAny(mapFromAny(projectMCP["mcpServers"])["legacy"])["command"] != "legacy-mcp" {
		t.Fatalf("project MCP = %#v", projectMCP)
	}
	foundURLWarning := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "https://example.com/i.md") {
			foundURLWarning = true
		}
	}
	if !foundURLWarning {
		t.Fatalf("missing URL warning: %v", plan.Warnings)
	}
}

func TestSourceScopeAndJSONCParsing(t *testing.T) {
	if got, err := SourceFromString("claude-code"); err != nil || got != SourceClaude {
		t.Fatalf("SourceFromString = %v, %v", got, err)
	}
	if _, err := SourceFromString("unknown"); err == nil {
		t.Fatal("unknown source accepted")
	}
	if got, err := ScopeFromString(""); err != nil || got != ScopeBoth {
		t.Fatalf("ScopeFromString default = %v, %v", got, err)
	}
	clean, err := stripJSONC([]byte(`{
		// comment
		"url": "https://example.com/a//b",
		/* block */
		"list": [1, 2,],
	}`))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(clean, &parsed); err != nil {
		t.Fatalf("cleaned JSON invalid: %v\n%s", err, clean)
	}
	if parsed["url"] != "https://example.com/a//b" {
		t.Fatalf("string mangled: %#v", parsed)
	}
}

func TestPlanImportDryRunAndScopeSelection(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	writeTestFile(t, filepath.Join(home, ".claude", "CLAUDE.md"), "User instructions", 0o644)
	writeTestFile(t, filepath.Join(project, "CLAUDE.md"), "Project instructions", 0o644)

	// Planning must not create any destination files.
	plan, err := PlanImport(Options{Source: SourceClaude, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Writes) != 2 {
		t.Fatalf("writes = %d, want 2:\n%s", len(plan.Writes), plan.Summary())
	}
	if _, err := os.Stat(filepath.Join(home, ".san")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created user .san: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".san")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created project .san: %v", err)
	}

	userOnly, err := PlanImport(Options{Source: SourceClaude, Scope: ScopeUser, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range userOnly.FilePaths() {
		if isWithinDir(project, path) {
			t.Fatalf("user scope planned project file %s", path)
		}
	}
	if len(userOnly.Writes) != 1 {
		t.Fatalf("user scope writes = %v", userOnly.FilePaths())
	}
	projectOnly, err := PlanImport(Options{Source: SourceClaude, Scope: ScopeProject, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range projectOnly.FilePaths() {
		if isWithinDir(home, path) {
			t.Fatalf("project scope planned user file %s", path)
		}
	}
	if len(projectOnly.Writes) != 1 {
		t.Fatalf("project scope writes = %v", projectOnly.FilePaths())
	}

	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, filepath.Join(home, ".san", "AGENTS.md")); !strings.Contains(got, "User instructions") {
		t.Fatalf("user AGENTS.md = %q", got)
	}
	if got := readTestFile(t, filepath.Join(project, "AGENTS.md")); !strings.Contains(got, "Project instructions") {
		t.Fatalf("project AGENTS.md = %q", got)
	}
}

func TestSourceAllResolvesConflictsDeterministically(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	writeTestFile(t, filepath.Join(home, ".claude", "commands", "deploy.md"), "---\ndescription: Claude deploy\n---\nClaude deploy body.\n", 0o644)
	writeTestFile(t, filepath.Join(home, ".codex", "prompts", "deploy.md"), "---\ndescription: Codex deploy\n---\nCodex deploy body.\n", 0o644)
	writeTestFile(t, filepath.Join(home, ".config", "opencode", "commands", "deploy.md"), "---\ndescription: OpenCode deploy\n---\nOpenCode deploy body.\n", 0o644)

	plan, err := PlanImport(Options{Source: SourceAll, Scope: ScopeUser, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	got := readTestFile(t, filepath.Join(home, ".san", "commands", "deploy.md"))
	if !strings.Contains(got, "Claude deploy body") || strings.Contains(got, "Codex deploy body") || strings.Contains(got, "OpenCode deploy body") {
		t.Fatalf("conflicting command winner = %q", got)
	}
	foundConflict := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "deploy.md") && strings.Contains(w, "already exists") {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("expected conflict warning for deterministic SourceAll order, got %v", plan.Warnings)
	}

	// Re-planning in the opposite source order (OpenCode only) does not
	// overwrite without Force.
	again, err := PlanImport(Options{Source: SourceOpenCode, Scope: ScopeUser, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Writes) != 0 {
		t.Fatalf("OpenCode import overwrote existing command: %v", again.FilePaths())
	}
}

func TestOpenCodeUnsupportedPermissionsAndCommandWarnings(t *testing.T) {
	home := realTempDir(t)
	project := realTempDir(t)
	writeTestFile(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{
  "permissions": [
    {"action": "glob", "resource": "*", "effect": "deny"},
    {"action": "task", "resource": "review", "effect": "allow"},
    {"action": "question", "resource": "*", "effect": "deny"}
  ],
  "commands": {
    "shellcmd": {"description": "Uses shell", "template": "Run !`+"`ls`"+` now."},
    "sub": {"description": "Runs as subtask", "agent": "review", "subtask": true, "model": "openai/gpt-6", "template": "Sub body"}
  }
}`, 0o644)

	plan, err := PlanImport(Options{Source: SourceOpenCode, Scope: ScopeUser, WorkDir: project, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(readTestFile(t, filepath.Join(home, ".san", "settings.json"))), &settings); err != nil {
		t.Fatal(err)
	}
	perms := mapFromAny(settings["permissions"])
	allow := stringList(perms["allow"], false)
	deny := stringList(perms["deny"], false)
	if !containsString(allow, "Agent(review)") {
		t.Fatalf("task permission should map to Agent, allow = %#v", allow)
	}
	if !containsString(deny, "AskUserQuestion") {
		t.Fatalf("question permission should map to AskUserQuestion, deny = %#v", deny)
	}
	for _, rule := range append(append([]string{}, allow...), deny...) {
		if strings.HasPrefix(rule, "glob") {
			t.Fatalf("unsupported glob action became a rule: %#v", rule)
		}
	}
	joined := strings.Join(plan.Warnings, "\n")
	for _, want := range []string{"glob", "shell interpolation", `sets "agent"`, `sets "model"`, "runs as a subtask"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing warning %q in:\n%s", want, joined)
		}
	}
}

func TestParseArgs(t *testing.T) {
	cases := []struct {
		args    []string
		source  Source
		scope   Scope
		force   bool
		dryRun  bool
		wantErr bool
	}{
		{args: nil, source: SourceAll, scope: ScopeBoth},
		{args: []string{"claude"}, source: SourceClaude, scope: ScopeBoth},
		{args: []string{"--dry-run", "opencode", "--scope", "project"}, source: SourceOpenCode, scope: ScopeProject, dryRun: true},
		{args: []string{"--scope=user", "-f", "codex"}, source: SourceCodex, scope: ScopeUser, force: true},
		{args: []string{"all", "--project"}, source: SourceAll, scope: ScopeProject},
		{args: []string{"--scope"}, wantErr: true},
		{args: []string{"--scope=bogus"}, wantErr: true},
		{args: []string{"unknown"}, wantErr: true},
		{args: []string{"--wat"}, wantErr: true},
		{args: []string{"claude", "codex"}, wantErr: true},
	}
	for _, tc := range cases {
		req, err := ParseArgs(tc.args)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseArgs(%v) succeeded, want error", tc.args)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseArgs(%v) error: %v", tc.args, err)
			continue
		}
		if req.Options.Source != tc.source || req.Options.Scope != tc.scope || req.Options.Force != tc.force || req.DryRun != tc.dryRun {
			t.Errorf("ParseArgs(%v) = %+v dryRun=%v, want source=%s scope=%s force=%v dryRun=%v", tc.args, req.Options, req.DryRun, tc.source, tc.scope, tc.force, tc.dryRun)
		}
	}
}
