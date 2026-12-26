# Slash Commands

## Overview

Slash commands are typed directly in the TUI input box. They trigger local UI actions or inject structured prompts without sending a regular chat message.

| Command | Function |
|---------|----------|
| `/quota` | Show the current model’s latest subscription quota snapshot (the same reading as the status bar); does not send a model request |
| `/models` | Select model and manage provider connections |
| `/providers` | Browse provider connections; OpenCode Go and OpenCode are listed at the top without an import, Enter opens that provider in Models to connect, `import` adds the rest of the OpenCode catalog, `refresh` reloads status |
| `/recipe` | Browse and apply manually saved workspace recipes (`new`, `use`, `clear`, `show`, `delete`, `rename`, `export`). Automatic recipe creation is off; session summaries come from `/recap` instead |
| `/persona` | Switch the active persona (alias: `/identity`) |
| `/clear` | Clear chat history |
| `/undo` | Revert the last user turn, the messages after it, and the file changes made by its tool calls, showing how many messages were reverted above the input bar |
| `/review` | Ask the model for a second-opinion review of the pending diff (works mid-turn, added to the conversation as an aside). Optional extra focus: `/review security of the token handling` |
| `/changes` | Review pending Git changes hunk by hunk in a card: Enter shows a hunk's diff, Ctrl+A stages the hunk, Ctrl+R reverts it in the working tree, Ctrl+X discards the whole file, Ctrl+G commits staged hunks; `/changes diff` prints the diff and `/changes commit <message>` commits directly |
| `/team` | Run parallel agents in isolated git worktrees (`/team <n> <task>`), then review and merge the winner: `/team list` opens the card (Enter full diff, Ctrl+M merge, Ctrl+D discard, Ctrl+S stop); also `/team diff <name>`, `/team merge <name>`, `/team discard <name>`, `/team stop <name>`. Worktrees live under the repo's common git dir on `omnia/team/<name>` branches |
| `/redo` | Restore the last undone turn, its messages, and its reverted file changes (repeatable for multiple undos) |
| `/tree` | Browse and switch branches in this session (`/tree label <name>` \| `clear` bookmarks the current head) |
| `/fork` | Fork the active branch into a new independent session |
| `/resume` | Browse and resume saved sessions; type to filter by title, model or conversation content (message text, tool calls and results, file paths) |
| `/history` | Browse session history and expand tool results |
| `/help` | Show commands grouped by task, then skills, custom commands and keys |
| `/tools` | Enable / disable tools |
| `/skills` | Manage skill states |
| `/agents` | Manage agents |
| `/tasks` | Inspect background tasks, review approvals and stop a task |
| `/subagents` | View subagents as a live tree; Enter opens the full child-session view (transcript, tool cards, direct prompt), Ctrl+P prompts, Ctrl+X stops; `/subagents prompt <task-id> <message>` and `/subagents stop <task-id>` work directly |
| `/context` | Show what is filling the context window; `/context cache` shows prefix-cache telemetry; `/context limit <window> <output>` \| `reset` overrides it |
| `/compact` | Compress conversation history |
| `/btw <question>` | Ask a side question, even mid-turn, without adding it to the conversation |
| `/recap` | Recap where this session stands: the goal, now, and the next step |
| `/init` | Create AGENTS.md and config files |
| `/memory` | View or edit instruction files and the repository's Auto Memory; `t` toggles Auto Memory and `d` repoints its directory without moving notes |
| `/reflect` | Configure Auto Memory (Recall, Update, and [index preview options](../concepts/auto-memory.md#index-preview)), Auto Skill, and [Recap](../concepts/aside.md#recap); press Tab to switch tabs |
| `/reflect memory` | Run a one-off [Auto Memory Update](../concepts/auto-memory.md#update) after an eligible completed turn, even when automatic Update is off; does not edit project instructions |
| `/mcp` | Manage MCP servers |
| `/marketplace` | Browse and install MCP servers from the bundled 14,954-server marketplace catalog (`/marketplace [query\|installed\|install <id> [KEY=value ...]\|info <id>\|test <name\|id>\|remove <name>]`); search covers name, id, command, category, and runtime |
| `/pair` | Pair another computer for serverless peer-to-peer remote tools (`/pair [create [name]\|join <code>\|status\|leave\|cancel\|unpair <computer>]`); alias `/remote` |
| `/plugin` | Manage plugins |
| `/reload-plugins` | Reload plugins and refresh plugin-backed components |
| `/import` | Import setup or sessions from OpenCode, Codex CLI, or Claude Code (`/import [opencode\|codex\|claude\|all] [--scope user\|project\|both] [--force] [--dry-run] [--sessions] [--session ID \| --current] [--limit N]`) |
| `/trust` | Trust the current folder so its own hooks, MCP servers, plugins and allow rules apply without restarting |
| `/think` | Cycle the active model's advertised reasoning efforts; `/think <effort>` selects one directly |
| `/loop` | Schedule recurring or one-shot prompts and manage loop jobs |
| `/flow` | Describe a goal to generate a blueprint for Review; `run <name>` launches a saved blueprint. Inspect, retry and stop through explicit subcommands. |
| `/search` | Select search engine for web search |
| `/settings` | Configure appearance, permissions and other settings |
| `/sandbox` | Confine local shell commands at the OS level: `/sandbox [off\|read-only\|workspace-write]`, `/sandbox network on\|off`; no argument shows the current mode. Persists to `~/.san/settings.json` |
| `/autopilot` | Configure the autopilot copilot (steers, system prompt, mission, and the **No human needed** fully-autonomous mode) |
| `/goal` | State a goal and let autopilot drive until it's met (`/goal <text>`, `/goal clear`) |
| `/auto` | Fully autonomous goal — autopilot drives to done and never asks you anything (`/auto <text>`, `/auto on`, `/auto off`) |
| `/name` | Name this session; in a group also sets your member name (`--role TEXT`) |
| `/group` | Team up with your other sessions and message them |
| `/quit` | Exit the application (`/exit` also works) |

`/reflect memory` replaces `/memory update`; the old command is no longer accepted.

## UI Interactions

- Commands are matched against the registry as the user types; a suggestion dropdown appears. A space after a command opens its subcommands (for example `/flow `, `/plugin `, `/mcp `, `/reflect `, `/memory `, `/loop `). Tab or Enter completes the highlighted path; another space opens the next level. `/flow show ` and `/flow run ` offer saved blueprint names; after `/flow run <name> ` the referenced input keys are offered as `key=` so the value can be typed immediately.
- Selector commands (`/models`, `/skills`, `/search`, etc.) open a scrollable picker overlay.
- `/marketplace` opens the bundled MCP Marketplace as a searchable card with **All** and **Installed** tabs (Tab/Shift+Tab switches, Left/Right also works when the search box is empty). Rows show category, runtime, popularity, and description; search matches every whitespace-separated token across name, id, command, category, runtime, and environment variable names. **Enter** installs a catalog server to `~/.san/mcp.json` and connects it (servers with environment variables open an **MCP Setup** card where Enter edits a value and the install row saves and connects; empty values are omitted). On an installed row Enter connects/reconnects, **Ctrl+E** edits marketplace environment variables, **Ctrl+T** probes the highlighted server's health, and **Ctrl+D** twice removes the server. The probe opens a throwaway connection (5s timeout), runs initialize and tools/list, and shows a `… checking` / `✓ ok` / `✗ error` badge on Installed rows without disturbing the live connection. `/marketplace installed` opens the Installed tab directly, `/marketplace install <id> KEY=value ...` installs non-interactively, `/marketplace info <id>` prints details and environment variables, `/marketplace test <name|id>` runs the same health probe from the command line, and `/marketplace remove <name>` uninstalls.
- `/pair` opens the **Pair Computers** card, which asks for a pairing code from the host (`XXXXXX-XX`, or `address#XXXXXX-XX` when UDP discovery is unavailable). On the host run `omnia serve` to print the single-use `XXXXXX-XX` code to the terminal; `/pair` can also create a code from the TUI card. The two computers connect directly over a WebRTC data channel using Google STUN servers (no cloud relay). Once a computer is connected, the built-in `Read`, `Write`, `Edit`, `Patch`, `Bash`, `LSP`, `WebFetch`, and `WebSearch` tool schemas gain an optional `computer` parameter naming the paired computer; when no computer is connected that parameter is not advertised at all. The same tool calls run locally when `computer` is omitted. Pairings persist so both sides can reconnect until `/pair leave` / `/pair unpair`.
- `/clear` immediately resets the visible conversation.
- `/undo` moves the active branch back to just before the most recent user message (removing that turn's assistant/tool messages too), rolls back files changed by those reverted tool calls (restoring earlier contents, removing newly created files, including changes made by subagents spawned in the turn), and shows `<N> messages reverted` above the composer bar. File snapshots live in the project's `snapshots/<session-id>/` store outside the worktree; when history has no snapshots or git is unavailable, `/undo` still reverts the conversation. The abandoned branch remains available in `/tree`.
- `/redo` reverses the most recent `/undo`: it switches back to the abandoned branch head, restores the reverted messages, and puts the reverted file changes back to their after-tool-call contents (including newly created files). Multiple undos stack, so repeated `/redo` calls restore each turn in order; the stack is cleared by a new prompt or branch switch. It shows `<N> messages restored` above the composer.
- Opening a subagent from `/subagents` replaces the transcript with that child session's full OpenCode-style view: complete user/assistant messages and expandable tool cards, a live status notice, and a context bar above the composer (`<parent> › <agent> · <description>` with `esc main session`). The composer prompts that subagent directly; while the prompt is empty, **Esc** returns to the parent session. Child transcript updates and tool results appear live while the subagent runs.
- `/subagents` lists both live tasks and finished subagents from earlier runs: completed/failed/stopped entries are restored from the session's persisted task logs and child sessions, so they remain inspectable (full transcript/tool cards) after a restart or `/resume`. Finished subagents from an earlier process can be viewed but not prompted; start a new Agent to continue their work.
- `/history`, or **Ctrl+O when idle**, opens the session transcript in the
  alternate screen, with the most recent tool result expanded. **Left/Right**
  (also `p`/`n` or Shift+Tab/Tab) selects a tool; **Enter** expands or collapses
  that result independently. Up/Down and PgUp/PgDn scroll; Home/End jumps to
  the transcript's ends. **Esc** returns with the prompt draft and cursor
  unchanged. While a turn runs, Ctrl+O keeps its existing inline expansion.
  The viewer includes messages skipped by resume and messages before context
  compaction. Loading is asynchronous, and the view is a snapshot when opened.
  It does not execute tools or print history back into native scrollback.
- `/think` cycles through the active model's advertised efforts and updates the
  status bar indicator. Available values depend on the model and connection:
  OpenAI API models may offer `max`, while a ChatGPT subscription model offers
  `ultra` only if its live Codex catalog lists it. An unsupported value prints
  the values available for the current model. `/think ultra` selects a catalog
  effort; it does not enable Codex Ultra's multi-agent mode.
- `/context` prints a stacked bar and a per-category breakdown into the transcript. The status bar's `X/Y` context figure says how full the window is; `/context` says what filled it. The total is the provider's measured size of the last call — its prompt plus its reply, which the next call sends back. The split across categories is estimated and scaled to that total.
- `/sandbox` reports the active mode, network setting, and backend. `/sandbox read-only` and `/sandbox workspace-write` confine subsequent local shell calls; `read-only` permits reads and execution but only device and temp writes, while `workspace-write` also permits writes under the workspace. `/sandbox network off` denies network access inside the sandbox. The mode persists across sessions in `~/.san/settings.json`. On a platform without a backend (or Linux without `bwrap`), the command warns and shell calls are refused while a mode is set rather than running unconfined.
- `/loop` has a dedicated reference page: see [Loop Scheduling Command](./loop.md).

## Importing setup from other agents

`/import` converts setup from Claude Code, Codex CLI, or OpenCode into San-native
files under `~/.san/` and `<project>/.san/`. Bare `/import` opens a source picker
with live file counts; `/import <source>` imports immediately, and `--dry-run`
previews the write list without touching disk. `--scope user|project|both`
selects where to look (default `both`).

The same migration is available from the shell:

```bash
omnia import                                # all detected setup sources
omnia import claude --scope project --dry-run
omnia import codex --force                  # replace differing files/MCP entries
omnia import opencode --json
omnia import opencode --sessions --current  # import the active OpenCode conversation
omnia import claude --sessions --limit 5    # recent sessions for this project
omnia import codex --sessions --session <id>
```

Imported assets cover `AGENTS.md`, rules, skills (with support files), agents,
commands, settings (permissions, env, model, hooks), and MCP servers. Existing
instructions, skills, agents, commands, and settings are preserved; conflicts
are skipped with warnings unless `--force` is set, and settings/MCP entries merge
additively. Project-scoped imports need `/trust` before project hooks, MCP
servers, and allow rules become active. See the
[importcompat package page](../packages/importcompat.md) for the conversion
matrix and merge rules.

### Importing conversation sessions

Add `--sessions` (or `/import --sessions` in the TUI) to also import transcripts:

- `--current` imports the active agent session using its environment ID:
  `OPENCODE_SESSION_ID` for OpenCode, `CODEX_THREAD_ID`/`CODEX_SESSION_ID` for
  Codex, and `CLAUDE_SESSION_ID`/`CLAUDE_CODE_SESSION_ID` for Claude Code. The
  source session does not need to live under the current project directory.
- `--session <id>` imports one specific source session by ID.
- Without either flag, `--sessions` imports up to `--limit N` (default 20) recent
  sessions whose source project directory matches the current project.

Imported sessions are created in the current San project store and appear in
`/resume`. User and assistant text is preserved, completed OpenCode compaction
summaries become native `context.compact` boundaries, and source tool/reasoning
blocks and machine/system notices are skipped. Re-importing the same source
session is skipped with a warning. OpenCode sessions are read read-only from
`opencode.db` under `$XDG_DATA_HOME/opencode` (or `~/.local/share/opencode`);
Codex rollouts come from `$CODEX_HOME/sessions` and `archived_sessions`; Claude
transcripts come from `~/.claude/projects` (or `$CLAUDE_CONFIG_DIR`).

See [Testing slash commands](../operations/command-testing.md#slash-commands) for package tests and interactive checks.

## Custom command templates

Markdown files under `~/.san/commands/` and `.san/commands/` expand positional placeholders before submission (using shell-style quoting, with whitespace fallback when quotes are unclosed):

- `$1`, `$2`, … — positional arguments
- `$@` — parsed arguments joined by spaces
- `$ARGUMENTS` — raw trimmed argument string
- `${1:-default}`, `${@:-default}`, `${ARGUMENTS:-default}` — fallback when missing or empty
- `${@:N}`, `${@:N:L}` — argument slices from 1-based index `N`

Prefix a recognized placeholder with `\` (for example `\$1`, `\$@`) to keep it literal. Unrecognized `$VAR` references are left untouched.
