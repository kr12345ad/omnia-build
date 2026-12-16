---
package: github.com/genai-io/san/internal/contextpack
layer: core
---

# contextpack

Builds a canonical, prefix-cache-aware layout of model context with a stable
prefix and an append-only dynamic tail.

## Purpose

Providers cache requests by prefix (`tools → system → messages`). `contextpack`
makes that boundary explicit for request builders and for cache telemetry.
Five stable slots (`tools`, `system`, `repo-map`, `recipe`, `history`) form
the cacheable prefix; per-turn material (user input, reminders, tool results)
belongs only in the dynamic tail.

The package has no San dependencies and operates on plain strings; it builds
model context, not terminal output. Renders walk a fixed slot order and one
fixed separator, never maps or clocks, so a no-op rebuild is byte-identical
and a tail-only append leaves the prefix and its fingerprint unchanged.
Changing a stable slot's content or block IDs changes the fingerprint and sets
`PrefixChanged` on the next `Build`.

The runtime follows the same discipline even where it sends the native
tool/system/message request directly: main and subagent system prompts exclude
volatile cwd/date (those travel in reminders), tool schemas are sorted
deterministically, the predefined-agent catalog rides in a tail reminder
instead of the Agent tool schema, the TUI waits for the startup MCP
auto-connect pass before building the first runtime so tool definitions do not
change mid-conversation, subagent cwd handoffs never rewrite the system
prompt, the fast-recall queue freezes existing request-only insertions and
appends new or edited batches after the native tail, default compaction
requests keep the prior conversation prefix and append their instruction as a
new user turn, and OpenCode gateway headers use a per-conversation session ID
for stable prompt-cache routing.

The TUI accumulates provider usage in `h.cacheUsage` for the session and
renders `/context cache` (and the status bar percentage) through
`Usage.Summary()` / `Usage.CacheHitRatio()`. Every inference step, including
held-out compaction attempts, is added via `Usage.Add`; switching or starting a
session resets the accumulator.

## Contract

```go
package contextpack

const Separator = "\n\n"

var (
	ErrUnknownSlot     = errors.New("contextpack: unknown slot")
	ErrUnknownTailKind = errors.New("contextpack: unknown tail kind")
)

type Slot string

const (
	SlotTools   Slot = "tools"
	SlotSystem  Slot = "system"
	SlotRepoMap Slot = "repo-map"
	SlotRecipe  Slot = "recipe"
	SlotHistory Slot = "history"
)

func Slots() []Slot

type Block struct {
	ID   string
	Text string
}

type TailKind string

const (
	TailUserInput  TailKind = "user-input"
	TailReminder   TailKind = "reminder"
	TailToolResult TailKind = "tool-result"
)

type TailEntry struct {
	Kind TailKind
	Text string
}

type Fingerprint string

func (f Fingerprint) Short() string

type Builder struct { /* unexported fields */ }

func NewBuilder() *Builder
func (b *Builder) SetSlot(slot Slot, blocks ...Block) error
func (b *Builder) AppendTail(entries ...TailEntry) error
func (b *Builder) Build() (Layout, Fingerprint)

type Layout struct { /* unexported fields */ }

func (l Layout) Fingerprint() Fingerprint
func (l Layout) PrefixChanged() bool
func (l Layout) Slot(slot Slot) []Block
func (l Layout) TailEntries() []TailEntry
func (l Layout) Prefix() string
func (l Layout) Tail() string
func (l Layout) Render() string
func (l Layout) String() string

type Usage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
}

func (u *Usage) Add(other Usage)
func (u Usage) TotalInputTokens() int
func (u Usage) CacheHitRatio() float64
func (u Usage) SavedTokens() int
func (u Usage) Summary() string
```

## Internals

- `Builder` stores stable slots in a fixed array indexed by `slotIndex`; render
  and fingerprint paths walk `slotOrder`, never a map.
- `SetSlot` and `AppendTail` copy caller input, and `Build` clones everything
  into `Layout`, so a snapshot never aliases live builder state.
- The fingerprint is SHA-256 over a domain tag plus length-prefixed slot names,
  block counts, block IDs, and block text for non-empty blocks. Empty blocks
  and slots contribute nothing; the tail is excluded.
- `Prefix` joins non-empty blocks and slots, `Tail` joins non-empty tail
  entries, and `Render` joins prefix and tail, all with `Separator`. Text is
  preserved verbatim and empty pieces never produce leading, trailing, or
  doubled separators.
- `AppendTail` validates every kind in a batch before appending; entries with
  empty text are skipped. Unknown slots or tail kinds return sentinel errors.
- `Usage` follows SDK usage semantics: `InputTokens`, `CacheReadTokens`, and
  `CacheWriteTokens` are disjoint. `Add` accumulates a request into the
  session total while clamping negative incoming values. `TotalInputTokens`
  sums the fields, `CacheHitRatio` is reads over that total (0 when empty),
  and `SavedTokens` is cache-read tokens. `Summary` formats token counts
  compactly (`k`, `M`).

## Lifecycle

Create one `Builder` per conversation or request series; it is not safe for
concurrent use. `Build` returns an immutable `Layout` value that can be copied,
retained, and read concurrently. There is no background state or shutdown.
The runtime uses the same prefix discipline directly on the native
tool/system/message request; the TUI uses `Usage` for session cache telemetry.

## Tests

```text
internal/contextpack/contextpack_test.go — no-op byte identity, tail-only append, prefix invalidation, deterministic ordering, separator behavior, empty slots, validation, snapshot immutability, fingerprint framing.
internal/contextpack/usage_test.go        — total/ratio/saved math, session accumulation, negative clamping, summary formatting.
```

## See Also

- Code: `internal/contextpack/`
- Concepts: [`concepts/context-management.md`](../concepts/context-management.md)
- Related packages: [`packages/runtime.md`](runtime.md), [`packages/app.md`](app.md)
- Reference: [`operations/cost-tracking.md`](../operations/cost-tracking.md)
