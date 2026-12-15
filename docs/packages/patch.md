---
package: github.com/genai-io/san/internal/patch
layer: feature
---

# patch

Line-anchored, filesystem-agnostic patch engine backing the `Patch` tool.

## Purpose

Applies hunks against immutable line anchors (`<line>:<2-char base36 hash>`)
instead of string matching, so a patch against a stale view fails with
structured details rather than editing the wrong lines. `internal/tool/fs`
adapts it as the `Patch` tool and writes committed files through
`internal/infra/atomicfile`; the pure package only depends on the standard
library. The tool returns compact model-facing output plus a structured,
fixed-shape `toolresult.PatchDetails` summary that is cache-friendly for the
TUI and session records.

## Contract

```go
package patch

type Anchor struct {
    Line int    `json:"line"`
    Hash uint16 `json:"hash"`
}

type Hunk struct {
    At     Anchor   `json:"at"`
    Delete int      `json:"delete"`
    Insert []string `json:"insert,omitempty"`
}

type FilePatch struct {
    Path  string `json:"path"`
    Hunks []Hunk `json:"hunks"`
}

type Set struct {
    Files []FilePatch `json:"files"`
}

type Stats struct {
    Added   int `json:"added"`
    Removed int `json:"removed"`
}

type FileResult struct {
    Path     string `json:"path"`
    Original []byte `json:"-"`
    Content  []byte `json:"-"`
    Stats    Stats  `json:"stats"`
    Hunks    int    `json:"hunks"`
}

type Staged struct {
    Files []FileResult `json:"files"`
}

type WriteFunc func(path string, data []byte) error

// Structured errors:
type AnchorError struct {
    Path       string
    Line       int
    Expected   uint16
    Actual     uint16
    Lines      int
    OutOfRange bool
}

type OverlapError struct {
    Path   string
    First  int
    Second int
    Line   int
}

type HunkError struct {
    Path    string
    Hunk    int
    Message string
}

var ErrMixedLineEndings = errors.New("mixed line endings; normalize the file before patching")

func HashLine(line string) uint16
func FormatHash(h uint16) string
func FormatAnchor(a Anchor) string
func (a Anchor) String() string
func ParseAnchor(s string) (Anchor, error)

func Apply(content []byte, file FilePatch) ([]byte, Stats, error)
func Stage(files map[string][]byte, set Set) (*Staged, error)
func (s *Staged) Commit(write WriteFunc) error
```

### Contract Rules

- `Apply`, `Stage`, and `Commit` are concrete functions rather than interfaces;
  the filesystem enters only through the `WriteFunc` callback.
- The caller owns the write implementation; the `Patch` tool supplies
  `atomicfile.WriteFile`, while tests supply in-memory stores.

## Internals

- `anchor.go` — FNV-1a (32-bit) reduced modulo 36² gives two base36 characters;
  `ParseAnchor` requires `<positive line>:<2 lowercase base36 chars>`.
- `apply.go` — validates every hunk and anchor against original content before
  any change, rejects overlapping hunks (including insertions inside deleted
  ranges), then applies sorted hunks in one pass. Hunks resolve against original
  lines, so they may be supplied in any order.
- Line endings: files are LF or CRLF (mixed endings are rejected with
  `ErrMixedLineEndings`); inserted lines inherit the file's ending, and the
  original final-newline state is preserved (deleting every line yields empty).
- `Stage` computes all files in memory and returns nothing on any failure;
  `Commit` restores already-written files through the same callback if a later
  write fails, joining rollback errors into the returned error.

## Lifecycle

No singleton or shared state. Each call builds its own `Staged` value that the
caller commits once; values are safe for concurrent use because nothing is
mutated after construction. The `Patch` tool runs the optional
`internal/verify` plan in the same call after a successful commit.

## Tests

```
internal/patch/patch_test.go — anchor format/hash stability, collisions, stale anchors, overlaps, CRLF, final newline, multi-file staging/rollback.
internal/tool/fs/patch_test.go — Read anchors opt-in, Patch permission diff, stale/multi-file atomicity, CRLF tool round-trip, verify-in-result.
```

## See Also

- Code: `internal/patch/`
- Tool adapter: [`packages/tool.md`](tool.md), `internal/tool/fs/patch.go`
- Verification: [`packages/verify.md`](verify.md)
- Layer: `feature`
