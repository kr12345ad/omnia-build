---
package: github.com/genai-io/san/internal/verify
layer: feature
---

# verify

Go-first post-patch verification: gofmt, affected-package mapping, targeted
build and test runs, and bounded diagnostics with source context.

## Purpose

The `Patch` tool calls `verify.Run` immediately after committing files so one
tool result carries both the patch summary and whether the affected Go code
still formats, builds, and passes targeted tests. Output is always bounded and
`VerifyResult.Summary` is a compact model-facing report; the structured result
maps into `toolresult.VerifyDetails` for the TUI and session records without
raw logs, keeping the result shape cache-friendly.

## Contract

```go
package verify

const DefaultTimeout = 120 * time.Second

type VerifyPlan struct {
    Build   bool          `json:"build"`
    Tests   string        `json:"tests,omitempty"` // bool/string: ""/"false" off, "true"/"all" all tests, else go test -run regexp
    Timeout time.Duration `json:"timeout,omitempty"`
}

type StepStatus string

const (
    StatusSkipped  StepStatus = "skipped"
    StatusPassed   StepStatus = "passed"
    StatusFailed   StepStatus = "failed"
    StatusTimedOut StepStatus = "timed_out"
)

type StepResult struct {
    Status    StepStatus    `json:"status"`
    Duration  time.Duration `json:"duration"`
    ExitCode  int           `json:"exitCode,omitempty"`
    Output    string        `json:"output,omitempty"`
    Truncated bool          `json:"truncated,omitempty"`
}

type ContextLine struct {
    Line int    `json:"line"`
    Text string `json:"text"`
}

type Diagnostic struct {
    Path      string        `json:"path"`
    Line      int           `json:"line,omitempty"`
    Column    int           `json:"column,omitempty"`
    Message   string        `json:"message"`
    Signature string        `json:"signature,omitempty"`
    Context   []ContextLine `json:"context,omitempty"`
}

type VerifyResult struct {
    OK          bool          `json:"ok"`
    Format      StepResult    `json:"format"`
    Build       StepResult    `json:"build"`
    Tests       StepResult    `json:"tests"`
    Packages    []string      `json:"packages,omitempty"`
    Diagnostics []Diagnostic  `json:"diagnostics,omitempty"`
    Duration    time.Duration `json:"duration"`
    Summary     string        `json:"summary"`
}

func (p VerifyPlan) EffectiveTimeout() time.Duration
func (p VerifyPlan) TestsEnabled() bool
func (p VerifyPlan) TestPattern() string
func ParseTestsValue(v any) (string, error)

func Run(ctx context.Context, dir string, changed []string, plan VerifyPlan) VerifyResult
```

### Contract Rules

- `Run` takes a concrete `VerifyPlan` and returns a concrete `VerifyResult`;
  there is no interface to mock. Callers narrow at the tool seam.
- `Tests` carries the bool/string option in normalized string form;
  `ParseTestsValue` converts JSON booleans or strings and validates `-run`
  regexps eagerly.

## Internals

- `format.Source` checks changed `.go` files in-process for gofmt compliance;
  the first differing line is reported as a diagnostic.
- `go list -e -json ./...` maps changed Go files (and `go.mod`/`go.sum`) to
  affected packages; `go build` and `go test -count=1` run only for those
  packages. A failed build skips tests.
- Commands run with `proc.DetachSession` and process-group cancellation on the
  `context` deadline, so a timed-out `go test` also stops its test binary.
- Capture keeps a bounded head and tail (48 KiB total) and result outputs are
  capped at 120 lines / 8 KiB. At most 8 compiler diagnostics are parsed, each
  enriched with ±5 source lines and the nearest function/type signature above
  the error line.
- `Summary` is one header line plus up to three diagnostics with context, or a
  bounded tail of failing test output; timeout and skipped states are named.

## Lifecycle

Stateless: every `Run` creates its own timeout context and child processes, and
nothing is cached between calls. It is safe to call concurrently; the `Patch`
tool invokes it synchronously after a successful commit.

## Tests

```
internal/verify/verify_test.go — temp-module passing build/tests, compile and test failures with context, test -run pattern, timeout, gofmt failure, bounded output.
internal/tool/fs/patch_test.go  — verification attached to the Patch tool result and details.
```

## See Also

- Code: `internal/verify/`
- Tool adapter: [`packages/tool.md`](tool.md), `internal/tool/fs/patch.go`
- Patch engine: [`packages/patch.md`](patch.md)
- Layer: `feature`
