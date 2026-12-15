---
package: github.com/genai-io/san/internal/importcompat
layer: feature
---

# importcompat

Imports setup and conversation sessions from OpenCode, Codex CLI, and Claude
Code and converts them into San-native files under `~/.san/` and
`<project>/.san/` plus San project sessions.

## Purpose

Moving to Omnia Build should not require rebuilding instructions, skills,
agents, commands, permissions, hooks, and MCP servers by hand. This package
reads each product's user and project configuration formats, normalizes them
into San's native layouts, and produces a reviewable dry-run `Plan` before
anything is written. Hosts (`omnia import`, TUI `/import`, and the legacy TUI
handler) own presentation, confirmation, and reloading; the package itself only
reads sources and plans or applies native files and sessions.

## Contract

```go
package importcompat

type Source string

const (
    SourceOpenCode Source = "opencode"
    SourceCodex    Source = "codex"
    SourceClaude   Source = "claude"
    SourceAll      Source = "all"
)

type Scope string

const (
    ScopeProject Scope = "project"
    ScopeUser    Scope = "user"
    ScopeBoth    Scope = "both"
)

type Options struct {
    Source       Source
    Scope        Scope
    WorkDir      string             // project working directory; empty uses os.Getwd
    HomeDir      string             // user home; empty uses os.UserHomeDir
    Getenv       func(string) string // environment lookup; nil uses os.Getenv
    Force        bool               // replace differing files and MCP entries
    Sessions     bool               // also import conversation sessions
    SessionID    string             // one explicit source session ID
    Current      bool               // active agent session from env var
    SessionLimit int                // recent project sessions cap; 0 uses 20
}

type FileWrite struct {
    Path   string
    Data   []byte
    Mode   fs.FileMode
    Kind   string
    Origin string
}

type ImportedSession struct {
    Source    Source
    SourceID  string
    Title     string
    Directory string
    CreatedAt time.Time
    UpdatedAt time.Time
    Items     []SessionItem
}

type SessionItem struct {
    Kind     string // "message" or "compaction"
    Role     string // "user" or "assistant"
    Text     string
    SourceID string
    Time     time.Time
    Model    string
    Provider string
}

type SessionImportResult struct {
    Imported int
    Skipped  int
    IDs      []string
}

type Plan struct {
    Source   Source
    Scope    Scope
    Writes   []FileWrite
    Sessions []ImportedSession
    Counts   map[string]int
    Warnings []string
}

func PlanImport(opts Options) (*Plan, error)
func (p *Plan) Apply() error
func (p *Plan) ApplySessions(ctx context.Context, workDir string) (SessionImportResult, error)
func (p *Plan) Summary() string
func (p *Plan) FilePaths() []string
func (p *Plan) SessionLines(limit int) []string
func ImportedSessionID(source Source, sourceID string) string

func SourceFromString(raw string) (Source, error)
func ScopeFromString(raw string) (Scope, error)

// Shared /import argument parser used by both TUI hosts.
type Request struct {
    Options Options
    DryRun  bool
}

func ParseArgs(args []string) (Request, error)
```

`PlanImport` never writes. `Plan.Apply` writes each staged file atomically and
`Plan.ApplySessions` writes normalized transcripts into the project's native San
session store. Planning is deterministic: `SourceAll` imports Claude Code, then
Codex, then OpenCode; when two sources target the same path the first one wins
and later ones are reported in `Warnings` unless `Force` is set.

## Conversions

All sources map to the same San-native targets: `AGENTS.md` (or a rule under
`rules/` when instructions already exist), `rules/*.md`, `skills/<id>/SKILL.md`
plus resource files, `agents/<name>.md`, `commands/<name>.md`, `mcp.json`, and
`settings.json` / `settings.local.json`.

| Source | Read | Conversion notes |
| --- | --- | --- |
| Claude Code | `~/.claude/` (`CLAUDE_CONFIG_DIR`) and `<repo>/.claude/`: `CLAUDE.md`, `rules/`, `skills/`, `commands/`, `agents/`, `settings.json`, `settings.local.json`; `<repo>/.mcp.json`; `~/.claude.json` (`mcpServers` and project-local `projects.<path>.mcpServers`) | Agent `tools` → `allow_tools`, `disallowedTools` → `deny_tools`, `permissionMode` (`plan` → `explore`, `acceptEdits`, `bypassPermissions`, `dontAsk`), `maxTurns` → `max-steps`. Settings permissions map directly; hooks convert `exec` args into a shell-quoted command, `streamable-http` becomes `http`, and `${CLAUDE_PROJECT_DIR}` is rewritten to the project root. |
| Codex CLI | `$CODEX_HOME` / `~/.codex/` and `<repo>/.codex/`: `config.toml`, `hooks.json`, `agents/**/*.toml`, `prompts/*.md`, `rules/*.rules`, `skills/`, `AGENTS.md` / `AGENTS.override.md`; `~/.agents/skills/` and `<repo>/.agents/skills/` | TOML config (`model`, `subagentModel`, `approval_policy` + `sandbox_mode`, `developer_instructions`, `model_instructions_file`, `shell_environment_policy.set`, `mcp_servers`, `hooks`). Agent TOML becomes Markdown; `features.shell_tool = false` denies `Bash`. `prefix_rule(pattern=[...], decision=allow\|prompt\|forbidden)` becomes `Bash(...)` allow/ask/deny rules. `${CODEX_HOME}` in hooks is rewritten. Legacy `prompts/` become commands. |
| OpenCode | `~/.config/opencode/` (`XDG_CONFIG_HOME`) and `<repo>/.opencode/`, plus project-root `opencode.json[c]`: config `agents`/`agent`/`mode`, `commands`/`command`, `skills`, `instructions`, `permissions`/`permission`, `mcp`; file assets under `agents/`, `agent/`, `commands/`, `command/`, `skills/`, `skill/` | JSONC is accepted. Agent permissions derive `mode`, `allow_tools`, and `deny_tools`; hidden/disabled agents and disabled MCP servers are skipped with warnings. MCP V2 `{servers: ...}` and V1 direct maps are read; local commands are arrays, remote transports map to `http`, `{env:NAME}` becomes `${NAME}`, disabled entries are skipped. Instructions files/globs become rules; URLs and network skill catalogs are skipped with warnings. |

MCP configs keep `${VAR}`, `${VAR:-default}`, and `${VAR-default}` placeholders;
San's MCP loader expands them from the environment or `~/.san/secrets.json` when
connecting, so credentials are not baked into generated files.

### Session conversion

`--sessions` adds transcript import. `--current` resolves the active session ID
from `OPENCODE_SESSION_ID`, `CODEX_THREAD_ID`/`CODEX_SESSION_ID`, or
`CLAUDE_SESSION_ID`/`CLAUDE_CODE_SESSION_ID`; `--session <id>` selects one
explicit source session; otherwise recent sessions whose source directory
matches the current project are imported up to `--limit` (default 20).

| Source | Session storage | Parsed content |
| --- | --- | --- |
| OpenCode | `$XDG_DATA_HOME/opencode/opencode.db` (default `~/.local/share/opencode/opencode.db`), read-only via pure-Go SQLite; `session_v2` and `session_message` tables | `user` text; assistant `text` content blocks (reasoning/tool blocks skipped); completed `compaction` summaries. Machine rows (`synthetic`, `system`, `idle`, switch events) are skipped. |
| Codex | `$CODEX_HOME/sessions/**/rollout-*.jsonl` and `archived_sessions/**/rollout-*.jsonl` | `session_meta` cwd/id; `response_item` messages with role `user`/`assistant`, stripping environment-context injections; tool calls/results and developer messages skipped. |
| Claude Code | `$CLAUDE_CONFIG_DIR/projects/*/*.jsonl` (default `~/.claude/projects`) | `user`/`assistant` `message.content` text blocks; sidechain/meta lines and tool_use/tool_result-only turns skipped; summary lines become titles. |

Each imported San session gets a deterministic storage ID derived from source
and source session ID, so re-importing skips already-imported conversations.
Assistant turns are recorded as native inference provenance; completed OpenCode
compactions become `context.compact` events. The last imported message is
stamped at import time so old transcripts still appear in the recent `/resume`
window. Source timestamps are preserved for history; `--dry-run` previews session
counts and titles without opening the San store.

### Merge and conflict rules

- Instructions: writes `AGENTS.md` when absent; if instructions already exist
  it appends a dedicated rule file so existing repository instructions survive.
- Skills: copied as a unit (including scripts/assets and executable modes); a
  conflicting file skips the whole skill unless `Force` is set.
- Agents/commands: normalized frontmatter; a differing destination is skipped
  with a warning unless `Force` is set.
- Settings: always merged additively. Permission rules are de-duplicated, env
  vars and hooks are added when missing, and `model` / `subagentModel` /
  `permissions.defaultMode` only fill empty values.
- MCP: servers are merged by name; a differing existing server is skipped unless
  `Force` is set.

## Internals

- `planner` projects staged writes over disk so idempotency and conflicts are
  evaluated in one pass; repeated imports produce no writes.
- `stripJSONC` accepts comments and trailing commas for OpenCode config without
  altering string contents.
- `codex.go` contains a small TOML map decoder plus a Starlark `prefix_rule`
  tokenizer/parser covering literal and nested alternative patterns.
- `convert.go` maps Claude-family hook events onto San's supported event list,
  warning and skipping unsupported events or handler types.
- `args.go` parses `/import` arguments consistently for both TUI hosts.
- `sessions_*.go` isolates source transcript discovery/parsing (OpenCode SQLite,
  Claude JSONL, Codex rollouts) behind the normalized `ImportedSession` model;
  `sessions.go` applies plans using San's typed `session.Store` writer and
  inference APIs.

## Lifecycle

There is no background state. `PlanImport` creates a short-lived planner and
returns an in-memory `Plan`; `Apply` writes the staged files via
`internal/infra/atomicfile`. Hosts reload settings, skills, commands, agents,
MCP servers, hooks, reminders, and instruction caches after applying. The new
TUI also starts MCP auto-connect for newly imported servers and notes when
project files await `/trust`.

## Tests

```
internal/importcompat/importcompat_test.go — full asset conversion, MCP/hooks/rules mapping, dry-run/scope selection, SourceAll conflicts, idempotency, Force, warnings, and argument parsing.
internal/importcompat/sessions_test.go      — OpenCode SQLite, Claude, and Codex session discovery/conversion, project filtering, compaction events, idempotent ApplySessions, and session flags.
internal/mcp/env_test.go                    — ${VAR} expansion and on-disk placeholder preservation.
```

## See Also

- Code: `internal/importcompat/`
- Related packages: [`opencodecompat`](opencodecompat.md), [`mcp`](mcp.md), [`setting`](setting.md), [`command`](command.md), [`skill`](skill.md), [`subagent`](subagent.md)
- Guide: [`slash-commands.md`](../guides/slash-commands.md)
- Reference: [`features.md`](../features.md)
