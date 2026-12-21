---
package: github.com/genai-io/san/internal/shellengine
layer: infrastructure
---

# shellengine

Persistent bounded shell execution: warm sessions, read-only Go fast paths, output compaction, resource locks, watchdog kills, and early-abort stream matching.

## Purpose

`internal/shellengine` keeps 2–4 warm shell processes alive over pipes, serves simple read-only commands in-process, compacts noisy output into an exit-code-aware delta, serializes mutating commands through canonical resource locks, and kills hung or prompting commands by process group.

The Bash tool (`internal/tool/fs/shell_engine.go`) now routes simple foreground commands (bash/zsh, no pipelines/redirection/expansion/control operators) through a warm pooled `shellengine.Pool` with shared locks and a bounded pool cache. Complex scripts, interactive prompt-responder executions, background tasks, and PowerShell keep the legacy per-command path so existing semantics stay intact. The package itself still owns execution mechanics only; permission checks, approval, presentation, and background tasks stay with callers.

## Contract

Public surface (verbatim from the package; see `types.go`, `pool.go`, `session.go`, `locks.go`, `stream.go`, `watchdog.go`, `compact.go`).

```go
package shellengine

const (
	MinPoolSize           = 2
	MaxPoolSize           = 4
	DefaultPoolSize       = MinPoolSize
	DefaultTimeout        = 120 * time.Second
	DefaultPromptGrace    = 150 * time.Millisecond
	DefaultMaxOutputBytes = 30000
	DefaultStreamChunks   = 16
)

var (
	ErrPoolClosed     = errors.New("shellengine: pool closed")
	ErrSessionClosed  = errors.New("shellengine: session closed")
	ErrIdleTimeout    = errors.New("shellengine: command idle timeout")
	ErrPromptDetected = errors.New("shellengine: interactive prompt detected")
	ErrAborted        = errors.New("shellengine: command aborted by output matcher")
	ErrSessionExited  = errors.New("shellengine: shell process exited")
)

type StopReason string

const (
	StopCompleted StopReason = ""
	StopTimeout   StopReason = "timeout"
	StopIdle      StopReason = "idle"
	StopPrompt    StopReason = "prompt"
	StopAborted   StopReason = "aborted"
	StopCanceled  StopReason = "canceled"
)

type Config struct {
	Shell           string
	Size            int
	Dir             string
	Env             []string
	Timeout         time.Duration
	IdleTimeout     time.Duration
	PromptGrace     time.Duration
	MaxOutputBytes  int
	DisableFastPath bool
	DisableLocks    bool
	Locks           *Locks
	Sandbox         sandbox.Profile
	Workspace       string
}

type Result struct {
	Command     string
	ExitCode    int
	Stdout      string
	Stderr      string
	Summary     string
	Delta       string
	Stop        StopReason
	Prompt      string
	AbortReason string
	TimedOut    bool
	Aborted     bool
	Truncated   bool
	FastPath    bool
	Duration    time.Duration
}

type Pool struct{ /* unexported */ }

func NewPool(configs ...Config) (*Pool, error)
func (p *Pool) Run(ctx context.Context, command string) (Result, error)
func (p *Pool) RunWithStream(ctx context.Context, command string, stream *Stream) (Result, error)
func (p *Pool) Locks() *Locks
func (p *Pool) Size() int
func (p *Pool) Close() error

type Session struct{ /* unexported */ }

func NewSession(configs ...Config) (*Session, error)
func (s *Session) Run(ctx context.Context, command string) (Result, error)
func (s *Session) RunWithStream(ctx context.Context, command string, stream *Stream) (Result, error)
func (s *Session) Cwd() string
func (s *Session) Alive() bool
func (s *Session) Close() error

type ResourceKind string

const (
	ResourceDir            ResourceKind = "dir"
	ResourceModule         ResourceKind = "module"
	ResourcePackageManager ResourceKind = "pkg"
)

type LockMode int

const (
	LockShared LockMode = iota
	LockExclusive
)

type Resource struct {
	Kind ResourceKind
	Key  string
	Mode LockMode
}

type Locks struct{ /* unexported */ }

func NewLocks() *Locks
func (l *Locks) Acquire(ctx context.Context, command, cwd string) (func(), error)
func (l *Locks) AcquireResources(ctx context.Context, resources []Resource) (func(), error)
func ResourcesFor(command, cwd string) []Resource

type Stream struct {
	Window int
	Match  func(chunk string) string
}

func WithStream(ctx context.Context, stream *Stream) context.Context
func PatternStream(patterns ...string) (*Stream, error)

type WatchdogConfig struct {
	IdleTimeout time.Duration
	PromptGrace time.Duration
}

type Watchdog struct{ /* unexported */ }

func NewWatchdog(cfg WatchdogConfig) *Watchdog
func (w *Watchdog) IdleTimeout() time.Duration
func (w *Watchdog) PromptGrace() time.Duration
func (w *Watchdog) Kill(cmd *exec.Cmd) error
func (w *Watchdog) DetectPrompt(text string) string

func DetectPrompt(text string) string
func Sanitize(text string) string
func Compact(text string, maxBytes int) (string, bool)
```

### Contract Rules

- `Run` returns `err == nil` for every command that ran to completion, including non-zero exit codes; inspect `Result.ExitCode`, `Stderr`, `Summary`, and `Delta`. Operational stops return a populated `Result` plus an error matching `ErrSessionClosed`, `ErrPoolClosed`, `ErrIdleTimeout`, `ErrPromptDetected`, `ErrAborted`, or the context error. `StopTimeout` also matches `context.DeadlineExceeded`.
- Constructors return concrete `*Pool` / `*Session`; optional `Config` may be omitted (`NewPool()` uses defaults).
- `Locks` and `Session` are concrete types because callers own their lifecycle and sharing explicitly.

## Internals

- **Session protocol (`session.go`)**: each shell runs with stdin/stdout/stderr pipes in its own session/process group (`proc.DetachSession` + `proc.StartGroup`). A command is single-quoted into an `eval ... </dev/null` wrapper so `cd`/`export`/functions persist, syntax errors do not kill the shell, and commands cannot consume the protocol lines from stdin. Unique random markers carry the exit code and tracked `$PWD` on both stdout and stderr; a per-stream scanner strips the marker line without losing a missing trailing newline or delaying unfinished prompt lines. Shell errors are reported through the same marker path. PowerShell uses an `Invoke-Expression` wrapper with a base64 command payload. When `Config.Sandbox` is enabled, the shell itself is started under the OS sandbox (`sandbox.Wrap`), so every command in the session inherits the confinement; a session that cannot be wrapped fails to start.
- **Pool scheduling (`pool.go`)**: `NewPool` starts 2–4 warm sessions eagerly. Sequential calls are sticky to the last completed session so stateful commands see prior `cd`/`export`; while that session is busy, concurrent calls use the other warm sessions. Dead sessions (after a timeout kill or shell `exit`) are replaced with a warm shell starting in the last tracked working directory.
- **Fast paths (`fastpath.go`)**: after a metacharacter-free tokenizer (`parseSimpleCommand`, rejecting pipes, redirects, globs, expansions, substitutions, and newlines), `ls`, `find`, `grep`, `cat`, `wc`, and `head` run using `os`/`filepath.WalkDir`/`regexp` with no subprocess. Unsupported flags or forms return handled=false and fall back to the shell; fast-path output goes through the same compaction and delta builder as the shell path. `Result.FastPath` reports which path ran.
- **Compaction (`compact.go`, `capture.go`)**: raw stdout/stderr are retained in a bounded head+tail capture buffer; `Sanitize` strips CSI/OSC/DCS/APC escapes and resolves `\r` progress overwrites to the last non-empty segment; consecutive identical non-empty lines collapse to one line plus `... (repeated N times)`; repeated 2–6 line stack-frame cycles (including Go frames differing only in numeric arguments/offsets) fold with `... (stack frames repeated N times)`; capping keeps head and tail so final error lines survive.
- **Locks (`locks.go`)**: canonical keys are symlink-resolved directories, nearest manifest root (`go.mod`, `package.json`, `Cargo.toml`, `pyproject.toml`, etc.), and package-manager names (`pkg:go`, `pkg:npm`, ...). Recognized read-only commands (including all-read-only compound segments) take shared dir/module locks; unknown, redirecting, or mutating commands take exclusive locks; mutating package managers also take exclusive `pkg:<manager>`. Resources are sorted before a FIFO context-aware read/write acquisition, avoiding deadlocks and honoring cancellation.
- **Watchdog and early abort (`watchdog.go`, `stream.go`)**: an output-silence timer kills idle commands; prompt detection watches the current unfinished line across stdout/stderr for `[y/N]`, `(y/n)`, password/passphrase/PIN prompts, and common confirmations, killing only after a grace period with the command still running. A `*Stream` from `WithStream`/`PatternStream` observes the first `Window` sanitized chunks (with a 256-byte carry for split patterns) and aborts on a non-empty match. All kills use the process group/PGID (`proc.TerminateGroup`).

## Lifecycle

- `NewPool` / `NewSession` eagerly start their shell process(es). `Pool` owns its sessions and replaces dead ones on release; `Session` lazily restarts its shell on the next `Run` after a kill or `exit`, in the last tracked working directory.
- `Pool.Run` is goroutine-safe: it checks out a warm session, acquires the pool lock set for the command's classified resources, runs the fast path or session, and releases lock then session. `Session.Run` serializes commands on one session. `Locks` is safe for concurrent use and its zero value is ready.
- `Close()` is idempotent on both types. `Pool.Close` terminates every session; in-flight `Run` calls return `ErrSessionClosed`/`ErrPoolClosed`. `Session.Close` interrupts an in-flight command by killing its process group.
- A watchdog kill, timeout, abort, or shell `exit` discards that shell's exported variables/functions; the next command gets a fresh shell in the tracked working directory. Normal non-zero exits keep the session and its state.
- Background jobs that keep the shell's stdout/stderr pipes open (`daemon &`) can interleave output with the next command; use dedicated sessions or detach stdio for long-lived background processes.

## Safety Limits

| Limit | Default | Config |
| --- | --- | --- |
| Warm pool size | 2 (clamped 2–4) | `Config.Size` |
| Per-command deadline when ctx has none | 120s | `Config.Timeout` (negative disables) |
| Idle watchdog | disabled | `Config.IdleTimeout` > 0 |
| Prompt grace before kill | 150ms | `Config.PromptGrace` (negative disables) |
| Compacted stdout/stderr cap | 30,000 bytes each | `Config.MaxOutputBytes` |
| Raw per-stream capture | `clamp(8×cap, 256KiB, 4MiB)` | derived |
| Early-abort window | 16 output chunks | `Stream.Window` |
| Process cleanup | whole process group/tree, SIGKILL | `proc.TerminateGroup` + Job Object on Windows |

- Command stdin is redirected from `/dev/null`; non-interactive environment defaults (`GIT_TERMINAL_PROMPT=0`, `DEBIAN_FRONTEND=noninteractive`, `NO_COLOR=1`, `PAGER=cat`, `GIT_PAGER=cat`) are added when unset.
- Fast paths are only attempted for metacharacter-free simple commands and are permission-gated by the caller. They do not expand globs, variables, aliases, shell functions, or redirections; any of those fall back to the shell. They read absolute paths and `..` exactly as the shell would, so callers must enforce path/workspace policy before invoking `Run`.
- Lock classification is conservative: unrecognized or unparsed compound commands take exclusive directory/module locks. Locking is skipped with `Config.DisableLocks`.

## Integration Notes (Replacing Bash Tool Internals Later)

- **Bash wiring.** `internal/tool/fs/shell_engine.go` creates a Pool per (shell, cwd, env fingerprint) after permission/approval, maps `Result` onto `toolresult.ToolResult` (stdout/stderr, exit-code/timeout/prompt errors, `LineCount`, `Tail`, and tracked `Cwd`), streams progress through `shellengine.Stream`, and evicts old pools with Close when more than 8 are cached. Complex commands remain on the legacy path.
- **Fast-path gating**: run existing permission preparation first. `Pool.Run` only decides execution; it never asks for approval. If the session's tracked cwd is untrusted (for example a non-host path), the pool automatically skips fast paths.
- **State ownership**: use one `Pool` per workspace/tool lifetime for sticky sequential state, or hold a `Session` directly when a conversation needs isolated persistent state. Pass a shared `*Locks` via `Config.Locks` if other tools/filesystem mutations should coordinate with shell mutations.
- **Current Bash features to preserve outside this package**: live progress streaming and background tasks (`internal/task`), pty-based prompt answering/credential responder (this engine detects and kills prompts instead of answering them), plugin env providers (pass resolved env via `Config.Env`), cwd tracking file/hook response (use `Session.Cwd()`), and shell-selection metadata (`proc.Shell` / `proc.Shells()`). A future responder hook can sit between `DetectPrompt` and the watchdog kill; `Stream` can carry auto-abort rules such as fatal deploy/test markers.
- **Output display**: `Result.Delta` is the model-facing compact payload; `Raw` full output is intentionally not retained. Callers needing exact raw bytes or image handling should stay on the current path until equivalent hooks exist.

## Tests

```
internal/shellengine/session_test.go   — persistent cd/export/functions, stdout/stderr separation, non-zero delta, syntax-error survival, timeout/idle/prompt/early-abort kills, close/exit recovery, explicit bash.
internal/shellengine/pool_test.go      — size clamping, sticky sequential state, concurrent warm sessions, session replacement after kills, shared lock integration, close behavior.
internal/shellengine/fastpath_test.go  — metacharacter tokenizer safety, handled/fallback commands, ls/cat/grep shell parity, find/wc/head behavior, error exit codes, cwd tracking after cd.
internal/shellengine/compact_test.go   — ANSI/progress sanitization, repeated-line and stack-frame folding, head/tail capping with UTF-8 safety, exit-0 summary, non-zero delta, capture buffer.
internal/shellengine/locks_test.go     — concurrent readers, serialized writers, read/write exclusion, canonical/symlink paths, module and package-manager locks, cancellation, classification.
internal/shellengine/watchdog_test.go  — prompt detection table, watchdog defaults, kill nil safety.
internal/shellengine/stream_test.go    — PatternStream matching/errors, cross-chunk carry, context hook.
internal/shellengine/sandbox_test.go   — sandboxed shell argv, unavailable-backend failure, real backend network denial and workspace writes when available.
```

## See Also

- Code: `internal/shellengine/`
- Related packages: [`packages/infrastructure.md`](infrastructure.md), [`packages/tool.md`](tool.md)
- Concepts: [`concepts/principles.md`](../concepts/principles.md)
- Operations: [`operations/dependency-rules.md`](../operations/dependency-rules.md)
