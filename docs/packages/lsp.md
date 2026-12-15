# lsp

Live Language Server Protocol support for Omnia Build: a small JSON-RPC stdio
client (`internal/lsp`) and the model-facing `LSP` tool (`internal/tool/lsp`).

## Behavior

- **Warm per-root manager**: one server process per (server command, project
  root). Servers start lazily when a query or code-writing tool needs them.
- **Default servers**: `gopls` for Go; `typescript-language-server` for
  TS/JS; `pyright-langserver`/`pylsp` for Python; `rust-analyzer`, `clangd`,
  `jdtls` when installed. Missing binaries are ignored.
- **Operations**: diagnostics, definition, references, hover, and document
  symbols. Requests use 1-based lines/columns and return compact formatted text.
- **Auto engagement**: `Write`, `Edit`, and `Patch` append live diagnostics to
  their tool output after a successful write when the file is inside a
  recognized project root (`go.mod`, `package.json`, `pyproject.toml`,
  `Cargo.toml`, etc.) and its server binary is available. Complex shell scripts
  and non-project files are not intercepted; failures/timeouts never fail a
  write. `SAN_DISABLE_LSP=1` disables auto-diagnostics; `SAN_LSP_TIMEOUT_MS`
  overrides the 4s budget.
- **`LSP` tool**: read-only queries for actions `diagnostics`, `definition`,
  `references`, `hover`, and `symbols`. It is parallel-eligible alongside
  `Read`/`WebFetch` in a batched tool call.

## Files

```
internal/lsp/client.go      JSON-RPC framing, lifecycle, requests, diagnostics
internal/lsp/manager.go     warm clients, server/root discovery, auto-diagnose
internal/lsp/types.go       Diagnostic/Location/Symbol and compact formatters
internal/tool/lsp/lsp.go    registered LSP tool schema and execution
internal/tool/fs/lsp_feedback.go  post-write auto-diagnostics hook
```

## Tests

```
internal/lsp/lsp_test.go            live gopls diagnostics/symbols/hover/auto (skipped if gopls absent), URI round-trip
internal/tool/fs/lsp_auto_test.go   Write tool auto-attaches gopls diagnostics
```
