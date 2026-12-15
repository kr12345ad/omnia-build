---
package: github.com/genai-io/san/internal/codeintel
layer: feature
---

# codeintel

Go structural code intelligence for model-facing reads: a deterministic AST
symbol index, compact skeletons, bounded symbol slices, approximate callers,
repo outlines, and the Read-mode selection helper.

## Purpose

`internal/codeintel` gives the `Read` tool a compact, AST-derived view of Go
files so the model can inspect signatures and one declaration plus its local
dependencies without loading whole files. It is a standalone, stdlib-only
feature package; `internal/tool/fs` consumes its `Select` helper for the
optional `mode` read. Non-Go paths are reported as unsupported by `Select`
instead of returning a fake skeleton; existing raw-file reads stay the fallback.

## Contract

`Symbol` is one top-level Go declaration. `Caller` is one approximate call-site
match. `Selection` is the bounded model-facing result of `Select`. `Index` is an
opaque handle built by `IndexDir` or `IndexFiles`.

```go
package codeintel

import (
	"errors"
	"fmt"
)

// SymbolKind classifies a top-level Go declaration.
type SymbolKind string

const (
	KindFunc      SymbolKind = "func"
	KindMethod    SymbolKind = "method"
	KindType      SymbolKind = "type"
	KindStruct    SymbolKind = "struct"
	KindInterface SymbolKind = "interface"
	KindVar       SymbolKind = "var"
	KindConst     SymbolKind = "const"
)

// Symbol describes one top-level Go declaration.
type Symbol struct {
	Name      string     // declared name; for methods, the method name
	Kind      SymbolKind // func, method, type, struct, interface, var, or const
	File      string     // slash-normalized indexed path
	StartLine int        // 1-based first line of the declaration
	EndLine   int        // 1-based last line of the declaration
	Signature string     // declaration signature without a function body
	Doc       string     // cleaned doc comment text, if any
	Exported  bool       // whether Name is exported
	Receiver  string     // base receiver type name for methods; empty otherwise
}

// Caller is one call-expression match returned by FindCallers.
type Caller struct {
	File        string // slash-normalized indexed file path
	Line        int    // 1-based line of the call expression
	Enclosing   string // enclosing top-level symbol: "Type.Method", "Func", or "package <name>"
	Approximate bool   // true when matching is name-based rather than type-resolved
	Note        string // explains why the result is approximate
}

// String renders the caller as "file:line enclosing".
func (c Caller) String() string {
	return fmt.Sprintf("%s:%d %s", c.File, c.Line, c.Enclosing)
}

// ReadMode selects how Select reads a Go file.
type ReadMode string

const (
	// ModeAuto picks symbol, range, skeleton, or full from the arguments and file size.
	ModeAuto ReadMode = "auto"
	// ModeSkeleton returns imports plus collapsed declarations without bodies.
	ModeSkeleton ReadMode = "skeleton"
	// ModeSymbol returns the named declaration plus directly referenced local symbols.
	ModeSymbol ReadMode = "symbol"
	// ModeRange returns a bounded raw line range.
	ModeRange ReadMode = "range"
	// ModeFull returns bounded raw file text.
	ModeFull ReadMode = "full"
)

// Selection is the bounded result of Select. Text is deterministic plain text
// with no column alignment; Tokens is an estimate, not an exact tokenizer count.
type Selection struct {
	Path        string   // path as requested
	Mode        ReadMode // mode actually used (auto resolves to one concrete mode)
	Text        string   // bounded, deterministic, model-facing text
	Tokens      int      // approximate token count of Text
	StartLine   int      // 1-based line anchor of the primary content; 0 when none
	EndLine     int      // 1-based last line anchored by the primary content; 0 when none
	Truncated   bool     // content was cut by a slice-dependency or token bound
	Unsupported bool     // file is not Go source; Text explains why
	Note        string   // caveat: unsupported, truncation, or omitted declarations
}

// MaxSelectTokens bounds text returned by Select (and by Skeleton and Slice).
const MaxSelectTokens = 1500

// MaxSliceDeps bounds the directly referenced declarations added by Slice.
const MaxSliceDeps = 8

// AutoFullMaxLines is the line count above which auto mode prefers a skeleton
// over a full read.
const AutoFullMaxLines = 80

var (
	// ErrSymbolNotFound is returned when Slice or Select cannot resolve a symbol.
	ErrSymbolNotFound = errors.New("codeintel: symbol not found")
	// ErrUnsupported is returned by Skeleton and Slice for non-Go files.
	ErrUnsupported = errors.New("codeintel: unsupported file type")
)

// IndexDir, IndexFiles, and the *Index methods live in index.go.
func IndexDir(root string) (*Index, error)
func IndexFiles(paths []string) (*Index, error)
func (idx *Index) Symbols() []Symbol
func (idx *Index) Lookup(symbol string) []Symbol
func (idx *Index) FindCallers(symbol string) []Caller
func (idx *Index) Outline() string

// Analysis helpers live in index.go, skeleton.go, slice.go, select.go, and parse.go.
func FindCallers(root, symbol string) ([]Caller, error)
func Outline(root string) (string, error)
func Skeleton(path string) (string, error)
func Slice(path, symbol string) (string, error)
func Select(path string, mode ReadMode, symbol string, startLine, endLine int) (Selection, error)
func IsGenerated(src []byte) bool
func EstimateTokens(text string) int
```

### Behaviour

- `IndexDir` walks `root` (the root itself is always scanned) and skips nested
  `vendor`, `testdata`, `node_modules`, and `.git` directories plus files with
  the standard `// Code generated ... DO NOT EDIT.` marker before `package`.
  Unparseable files are skipped so one bad file does not abort a repository
  scan. `File` is slash-normalized and relative to `root`.
- `IndexFiles` indexes explicit Go files in sorted path order, skips non-Go and
  generated files, and returns an error for unreadable or unparseable Go files.
- `Skeleton` returns imports plus collapsed type, struct, interface, function,
  and method signatures with `Lstart-end` line ranges. Function and method
  bodies, doc comments, and package-level `const`/`var` declarations are
  omitted to stay compact (typically near a 150-token context; values are
  available through `Slice` references and `Outline`).
- `Slice` returns the target declaration with its doc comment and body, then
  each directly referenced local type, constant, variable, or helper from the
  same package directory (sorted, de-duplicated per declaration, bounded by
  `MaxSliceDeps` and `MaxSelectTokens`). References are direct only, never
  transitive. Grouped `const`/`var` declarations are included as a whole so
  `iota` stays valid; grouped types render standalone. Symbol selectors accept
  `Name`, `Receiver.Method`, `(*Receiver).Method`, and generic forms such as
  `(*Set[T]).Add`. Ambiguous bare method names return an ambiguity error.
- `FindCallers` is name-based: it matches identifiers, selector `.Method`/`.Pkg`
  calls, parenthesized calls, and generic instantiations such as `Map[int, string](...)`.
  Every result sets `Approximate: true` with a note because receiver, package,
  and argument types are not resolved (type conversions match too). Results are
  de-duplicated by file, line, and enclosing symbol, and sorted by file/line.
- `Outline` lists top-level symbols only, grouped by directory and file in
  sorted slash-path order; struct and interface bodies collapse to `struct{}`/
  `interface{}` and long signatures are rune-truncated at 120 runes.
- `Select` is the model-facing helper. `auto` resolves in this order: non-empty
  `symbol` -> `symbol`; positive `startLine`/`endLine` -> `range`; Go file over
  `AutoFullMaxLines` lines or roughly 500 tokens -> `skeleton`; otherwise
  `full`. Explicit `skeleton` and `full` ignore symbol/range arguments.
  `symbol` requires a symbol; missing symbols wrap `ErrSymbolNotFound`. `range`
  is 1-based inclusive, defaults omitted start/end to `1`/EOF, clamps past EOF,
  and returns an explained empty result when the start is beyond EOF.
- Non-Go paths in `Select` return `Unsupported: true`, a clear `unsupported:`
  text, and a nil error, for every mode; `Skeleton` and `Slice` return an error
  wrapping `ErrUnsupported`.
- Output is deterministic plain text with no column alignment: signatures
  collapse runs of whitespace outside literals, truncation works on runes, and
  ordering is stable. `EstimateTokens` is a deterministic heuristic for
  budgeting (identifier runs plus punctuation), not a tokenizer billing count.

### Read-tool integration

`internal/tool/fs/read.go` calls `Select` when the model supplies
`mode=auto|skeleton|symbol|range`; `mode=full`, no mode, and `anchors=true`
keep the ordinary numbered read. The implementation returns `Selection.Text`
as `ToolResult.Output`, records the file as read, and puts the resolved mode,
line range, token estimate, and truncation note in metadata/hook data.
Non-Go files and auto reads that cannot parse fall back to the raw read:

```go
sel, err := codeintel.Select(filePath, codeintel.ReadMode(mode), symbol, startLine, endLine)
if err == nil && !sel.Unsupported {
    return readTool.codeIntelResult(filePath, info, sel, start)
}
// Explicit skeleton/symbol errors surface; auto and unsupported paths fall
// back to the numbered read.
```

## Internals

- `parse.go` — `go/parser`/`go/ast` parsing, top-level declaration collection,
  doc extraction, no-body signatures via `go/format` with stripped comments,
  `plainFormat` whitespace normalization, `IsGenerated`, and source-line
  helpers. Values in grouped declarations share the `GenDecl` line range.
- `index.go` — `IndexDir`/`IndexFiles` scanning, precomputed symbols and call
  sites, `Lookup`, `FindCallers` (unwraps `ParenExpr`/`IndexExpr`/`IndexListExpr`
  and selects `Ident`/`SelectorExpr.Sel`), and grouped `Outline` rendering.
- `skeleton.go` — compact package/imports/declaration skeleton without bodies;
  struct/interface fields are kept and aligned only by plain indentation.
- `slice.go` — symbol resolution and selector normalization (strips receiver
  sugar and type brackets), same-package sibling scan for local references,
  AST identifier walk excluding definitions/selector members, dependency
  ordering/dedupe/bounds, and raw declaration extraction (standalone
  declarations use source lines; grouped types render standalone).
- `select.go` — `EstimateTokens`, line/rune-aware token budgeting with
  truncation markers, and `Select`'s mode resolution, range clamping, and
  unsupported-file handling.

## Lifecycle

- Stateless package functions parse on demand. `Index` is immutable after
  construction and safe for concurrent reads; it holds no file handles or
  goroutines. Callers own the index lifetime.
- `Slice` scans the target file's directory for same-package siblings on each
  call; it skips generated siblings, `_test.go` siblings for non-test targets,
  and sibling parse errors. `IndexDir` does not retain ASTs.

## Tests

```
internal/codeintel/index_test.go     — index coverage, skip rules, generated detection, callers, outline, determinism, lookup, token estimator.
internal/codeintel/skeleton_test.go  — imports/signatures/generics/nested types/line ranges, no-body assertions, token budget, explicit generated file, unsupported/error cases.
internal/codeintel/slice_test.go     — target + direct references, cross-file deps, grouped types/consts, method selectors, ambiguity/missing symbol, dependency and token bounds.
internal/codeintel/select_test.go    — auto resolution, all modes, range semantics, bounds/rune safety, unsupported non-Go results, deterministic output.
internal/codeintel/testdata/fixture/ — Go fixtures (service, extras, extra, callers, generated, notes.md) plus nested testdata/node_modules skip trees (tests build vendor/.git trees in temp dirs).
```

## See Also

- Code: `internal/codeintel/`
- Tool consumers: [`packages/tool.md`](tool.md) (`internal/tool/fs/read.go` is the intended consumer)
- Layer: `feature`
