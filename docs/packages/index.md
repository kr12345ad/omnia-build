# Packages

Implementation notes, listed by package. See the [package map](package-map.md)
and [dependency rules](../operations/dependency-rules.md) for ownership and layers.

| Package | Purpose |
|---|---|
| [runtime](runtime.md) | Main agent lifecycle |
| [app](app.md) | Terminal UI and event routing |
| [mail](mail.md) | Agent messaging |
| [cmd](cmd.md) | CLI entrypoint and wiring |
| [command](command.md) | Slash commands |
| [core](core.md) | Shared agent contracts |
| [contextpack](contextpack.md) | Prefix-cache-aware context layout and cache telemetry |
| [cron](cron.md) | Scheduled and recurring tasks |
| [hook](hook.md) | Lifecycle hooks |
| [upgrade](upgrade.md) | Verified release checks and binary replacement |
| [infrastructure](infrastructure.md) | Logging, secrets, files, and process helpers |
| [shellengine](shellengine.md) | Persistent shell pool, fast paths, output compaction, and locks |
| [inspector](inspector.md) | Transcript inspection and replay |
| [llm](llm.md) | Models and providers |
| [mcp](mcp.md) | External tool servers |
| [opencodecompat](opencodecompat.md) | Read-only OpenCode provider compatibility |
| [importcompat](importcompat.md) | Import setup from OpenCode, Codex CLI, and Claude Code |
| [patch](patch.md) | Line-anchored atomic patches (`Patch` tool) |
| [verify](verify.md) | Go-first post-patch build/test verification |
| [plugin](plugin.md) | Extension installation and loading |
| [reminder](reminder.md) | Context reminders |
| [search](search.md) | Web search backends |
| [codeintel](codeintel.md) | Go AST structural slicing and symbol index |
| [lsp](lsp.md) | Live Language Server Protocol client, auto-diagnostics, and `LSP` tool |
| [reflect/skill](auto-skill.md) | Auto Skill review and validated changes |
| [recipe](recipe.md) | Workspace recipes, learned profiles, and session bindings |
| [session](session.md) | Session persistence, resume, and fork |
| [setting](setting.md) | Configuration and permission decisions |
| [skill](skill.md) | Skill loading and visibility |
| [subagent](subagent.md) | Subagent definitions and execution |
| [task](task.md) | Background tasks and progress |
| [tool](tool.md) | Tool schemas and execution |
| [flow](flow.md) | Collaboration blueprints and subagent scheduling |

Use package names for filenames and `.zh.md` for translations.
New package pages follow the [template](TEMPLATE.md).
