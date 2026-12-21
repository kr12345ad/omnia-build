---
package: github.com/genai-io/san/internal/sandbox
layer: infrastructure
---

# sandbox

Builds OS-level sandbox wrappers for locally executed shell commands.

## Purpose

`internal/sandbox` turns a resolved profile (mode plus network policy) into a
wrapped argv the shell tool and shell engine can spawn: seatbelt through
`sandbox-exec` on macOS, bubblewrap (`bwrap`) on Linux. It is a leaf package
depending only on the standard library, so execution code can use it without
pulling in settings or application packages. It owns wrapper construction, not
policy: reading `settings.json` and deciding when to sandbox stay with
`internal/setting` and `internal/tool/fs`.

## Contract

```go
package sandbox

type Mode string

const (
	ModeOff            Mode = "off"
	ModeReadOnly       Mode = "read-only"
	ModeWorkspaceWrite Mode = "workspace-write"
)

func (m Mode) String() string
func (m Mode) Valid() bool
func ParseMode(s string) (Mode, error)
func ModeFromString(s string) Mode

type Profile struct {
	Mode    Mode `json:"mode"`
	Network bool `json:"network"`
}

func (p Profile) Enabled() bool
func (p Profile) String() string

func Platform() string
func Check(profile Profile) error
func Wrap(profile Profile, workspace string, argv []string) (wrapped string, wrappedArgv []string, ok bool, reason string)
func ShellJoin(argv []string) string
func ShellQuote(s string) string
func WithProfile(ctx context.Context, p Profile) context.Context
func ProfileFromContext(ctx context.Context) (Profile, bool)
```

### Contract Rules

- `Wrap` returns `ok == false` for an off profile, a platform without a backend,
  or a missing helper executable. Callers must not treat the original argv as
  sandboxed in that case; `reason` says why.
- `wrappedArgv` is authoritative. `wrapped` is the same argv rendered as a
  POSIX shell line for callers that only have a string, quoted by
  `ShellQuote`.
- `Check` validates backend availability only; `Wrap` also validates that a
  `workspace-write` workspace exists.
- A `Profile` with an empty mode means off. `Network` is a plain bool; the
  settings layer supplies its `true` default.

## Internals

- **Profile (`sandbox.go`)**: `ParseMode` accepts canonical names plus a few
  spelling variants and rejects typos, while `ModeFromString` is the tolerant
  settings loader that maps anything unrecognized to off.
- **Seatbelt (`seatbelt.go`)**: renders an SBPL profile that allows everything
  by default, denies `file-write*`, then re-allows device sinks and temp paths
  (plus the workspace in `workspace-write`). `network: false` adds
  `(deny network*)`. Paths are canonicalized through `EvalSymlinks` because the
  kernel matches `/private/var/...` even when the caller wrote `/var/...`, and
  are escaped as SBPL strings.
- **Bubblewrap (`bwrap.go`)**: `--ro-bind / /`, fresh `/dev` and `/proc`, a
  private tmpfs `/tmp`, and a writable bind of the caller's temp directory when
  it is outside `/tmp`. The workspace is re-exposed after those mounts
  read-only, or writable in `workspace-write`; `network: false` adds
  `--unshare-net`; `--die-with-parent` keeps the sandbox from outliving its
  caller.
- **Platforms (`platform_*.go`)**: build-tagged backend lookup and argv
  assembly. Unsupported GOOS values return a reason naming the platform.

## Lifecycle

Pure functions with no state and nothing to shut down. `WithProfile` carries a
resolved profile through a tool execution context; `ProfileFromContext`
distinguishes an explicit off profile from no profile. Wrapper processes
inherit the caller's process group, so existing process-group cleanup still
reaches sandboxed children.

## Tests

```
internal/sandbox/sandbox_test.go    — mode parsing, profile enablement, shell quoting, workspace validation, fake backend in PATH, context round trip.
internal/sandbox/seatbelt_test.go   — SBPL per mode/network, workspace escaping, temp allowances, argv shape.
internal/sandbox/bwrap_test.go      — bind/tmpfs/network arguments per mode, command preservation, path containment.
```

## See Also

- Code: `internal/sandbox/`
- Related packages: [`packages/shellengine.md`](shellengine.md), [`packages/setting.md`](setting.md), [`packages/tool.md`](tool.md)
- Guides: [`guides/configuration.md`](../guides/configuration.md), [`guides/slash-commands.md`](../guides/slash-commands.md)
