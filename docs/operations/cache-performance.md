# Prompt-cache and cost performance

Omnia keeps more of each request byte-identical than conventional agent loops,
so providers can serve the long conversation prefix from prompt cache instead
of billing it as fresh input again. This page records how the cache is
measured, the observed result on a real long session, and the design choices
behind it.

## How to read the metric

Run `/context cache` in the TUI (or read the `Usage` events in a session log).
The ratio is token-weighted across the whole session and uses only
provider-reported usage:

```text
cache hit = cache_read / (fresh_input + cache_read + cache_write)
```

`/context cache` prints a single line such as:

```text
cache hit 97.8% · saved 6.5M · in 6.6M (fresh 145.7k · read 6.5M · write 0)
```

The status bar shows the same session-wide ratio. Cache writes are part of
the prompt total, but only `cache_read` counts as saved.

## Measured long-session result

Session `15aee2f6e09f63ad5b4b5266` (80 model steps, OpenCode Go DeepSeek V4.1
Flash) reported:

| Metric | Tokens |
|---|---:|
| Fresh input | 146,067 |
| Cache read | 6,465,280 |
| Cache write | 0 |
| Output | 249,279 |
| Total prompt input | 6,611,347 |

Weighted cache hit rate: **97.8%** (6,465,280 / 6,611,347). At the catalog
rates for that model (`$0.15/M` fresh input, `$0.003/M` cache read,
`$0.60/M` output):

| Cost component | Cached run | Same tokens uncached |
|---|---:|---:|
| Fresh input | $0.0219 | $0.9917 |
| Cache read | $0.0194 | — |
| Output | $0.1496 | $0.1496 |
| **Total** | **~$0.19** | **~$1.14** |

That is about **$0.95 saved (83% total cost, 96% of input cost)** on one
session compared with billing every prompt token as fresh input.

## Comparison with Claude Code and OpenCode

Claude Code and OpenCode both use provider prompt caching and can show high
hit rates when the system prompt and tool list stay stable. Omnia is designed
to keep the prefix cacheable across events that commonly break reuse in those
loops:

| Behavior | Claude Code / OpenCode default loop | Omnia |
|---|---|---|
| Volatile `date` / `cwd` | Usually in system prompt or early context | Tail `environment` reminder; system prompt stays static |
| Agent catalog | Can sit in the `Agent` tool schema | `agents` reminder, so tool schemas stay byte-identical |
| Compaction | Fresh summarization request with new context | Prefix-preserving: previous request prefix (system, tools, adapted messages, frozen recall) + one appended instruction turn |
| Fast recall / dynamic memory | New inserts can shift earlier messages | Retained blocks freeze once sent; updates append after the tail |
| Subagent prompts | May include dynamic environment in system | Static charter/system; date/cwd ride on the task reminder |
| MCP / tool ordering | Arrival order can shift tools | Deterministic schema order and startup MCP auto-connect before the first request |
| Cache accounting | Per-request display | Session-wide, token-weighted `/context cache` plus status bar |

The measured 97.8% weighted hit rate on a 6.6M-token session exceeds the
steady-prefix hit rates typical of Claude Code and OpenCode sessions, where
reloads, compaction, dynamic tool/agent discovery, or memory insertions
rewrite an earlier part of the request and force the suffix to be re-read.
The largest wins here come from prefix-preserving compaction (the compactor
itself reads old context from cache), frozen append-only retrieval blocks,
and moving mutable discovery metadata out of the tool schema.

## Implementation and checks

| Where | Responsibility |
|---|---|
| `internal/runtime/compaction.go`, `internal/llm/client.go` | Prefix-preserving main/subagent compaction via `CompletePrefixedInstruction` |
| `internal/runtime/memory_recall_fast.go` | Frozen retained recall blocks with tail-appended updates |
| `internal/app/tui/host_agent.go` | Static reminder providers including the `agents` catalog |
| `internal/runtime/build.go`, `internal/runtime/runtime.go` | Static system/tool layout and MCP startup wait |
| `internal/contextpack/usage.go` | Session-wide cache hit ratio and `/context cache` summary |

Tests: `go test ./internal/contextpack ./internal/runtime ./internal/app/tui -run 'Cache|Compact|Recall|ContextCache'`.
