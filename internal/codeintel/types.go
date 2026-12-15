// Package codeintel provides Go structural code intelligence for model-facing
// reading: a deterministic AST symbol index, compact skeletons, bounded symbol
// slices, approximate caller search, repo outlines, and the Read-mode selection
// helper. It uses only the Go standard library and never includes function
// bodies in skeleton output.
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
