---
package: github.com/genai-io/san/internal/mcp
layer: feature
---

# mcp

Model Context Protocol (MCP) client — connects to external MCP servers,
lists their tools, and routes tool calls to the corresponding server.

## Purpose

MCP is how San talks to **external** tool providers (file system
servers, GitHub servers, custom user servers, …). Each configured MCP
server is a separate subprocess (`stdio`) or HTTP endpoint that publishes
a list of tools; this package maintains the connection, surfaces those
tools as `core.ToolSchema` to the agent loop, and dispatches calls
through `ServerSet.CallTool`.

Config lives at `<project>/.san/mcp.json` (San) or
`<project>/.claude/mcp_servers.json` (Claude-compat). String fields
(`command`, `args`, `env`, `url`, `headers`) expand `${VAR}`,
`${VAR:-default}`, and `${VAR-default}` when a server is loaded, resolving from
the process environment first and `~/.san/secrets.json` second; `\${VAR}` is a
literal. Placeholders stay unexpanded on disk, so imported portable configs keep
working.

When launched at a worktree root, native project configuration comes from that
worktree's `.san/mcp.json`, not the main checkout's copy. Git-tracked configuration
is available when present in the checked-out commit; uncommitted/ignored files are
not automatically shared, and subsequent edits are independent. Missing project
configuration does not trigger a main-checkout fallback. User-level configuration
and the existing `mcp.local.json` compatibility precedence remain unchanged.
Workspace trust still gates project servers; loading configuration does not connect
or execute them. Session-owned MCP processes use the session's execution directory.

## Contract

`mcp.ServerSet` holds the configured servers by name, including disabled or
not-yet-connected servers. Each live connection belongs to one server in the
set. `List` shows the servers; `Connect` and `Disconnect` change their live
connections. `ToolSchemas` lists tools and `CallTool` routes a call to the
server that provides it.

`mcp.Default()` returns the package-level set. `mcp.NewSession(...)` creates
a separate set for a session. Tests can replace the default with `SetDefault`
or restore an empty set with `ResetDefault`.

## Lifecycle

- Construction: `Initialize(Options{CWD, PluginServers})` reads config,
  merges plugin-supplied servers, but does **not** connect.
- Per-connect: `ConnectAll(ctx)` connects enabled servers in order. On a connection
  failure it closes the owned clients and returns an error.
- Reload: `/mcp` slash command edits config and reconnects.
- Concurrency: the server set is mutex-protected; per-client message routing
  is goroutine-safe.

## Marketplace

The MCP Marketplace is the runnable-server catalog mirrored from the Omnia
desktop app (`packages/app/src/mcp/marketplace.json`, generated from the
official MCP registry, Docker MCP catalog, and npm download counts). The
14,954-entry snapshot is embedded from `internal/mcp/marketplace.json` and
decoded lazily the first time `/marketplace` opens, so it works offline and
adds nothing to startup.

`mcp.LoadMarketplaceCatalog` returns the cached servers ordered by popularity.
`MarketplaceFilterServers` mirrors the desktop filters (tokenized query across
name/description/id/command/category/runtime, category, runtime, popular/name
sort, offset/limit). `MarketplaceServerKey`/`UniqueMarketplaceServerKey` derive
and deduplicate safe config names, `MarketplaceServerConfig` builds a standard
stdio `ServerConfig` from the catalog command plus non-empty env values, and
`MarketplaceFindServer` resolves an id, command, name, or unique query. The TUI
`/marketplace` command uses these helpers to browse/search, prompt for env
values, install to the user scope, connect, configure, and remove servers.

`mcp.CheckHealth(ctx, ServerConfig, timeout)` probes an installed server without
touching its live connection: it starts a throwaway `Client`, performs the MCP
initialize handshake and `tools/list`, and always tears the child process down.
It returns `HealthResult{OK, ToolCount, Latency, Err}`. The probe is bounded by
`DefaultHealthTimeout` (5s) plus the transport's bounded teardown, so a server
that never answers cannot hang the UI. The Marketplace shows the result as a
`… checking` / `✓ ok` / `✗ error` badge on Installed rows (**Ctrl+T** probes the
highlighted row; `/marketplace test <name|id>` does the same from the command
line).

## Tests

```
internal/mcp/config_test.go               — config parse/merge.
internal/mcp/worktree_config_test.go      — checked-out config, isolated edits, trust and runtime cwd.
internal/mcp/server_set_connecting_test.go  — connect/disconnect cycles.
internal/mcp/hooks_test.go                — lifecycle hook emission.
internal/mcp/marketplace_test.go          — embedded catalog, filters, keys, env config, lookup.
internal/mcp/health_test.go               — health probe success, bad command, timeout, and child cleanup.
```

## See Also

- Code: `internal/mcp/`
- Tools: [`packages/tool.md`](tool.md) (MCP tools register here via `core_adapter`)
- Plugins: [`packages/plugin.md`](plugin.md) (plugins can ship MCP servers)
- Reference: [`guides/configuration.md`](../guides/configuration.md)
- Concepts: [`concepts/extension-model.md`](../concepts/extension-model.md)
- Layer: `feature`
