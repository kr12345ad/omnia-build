// Package patch implements a line-anchored, filesystem-agnostic patch engine.
//
// An anchor names a 1-based line and a two-character base36 hash of that line's
// exact content (without its line ending). Every anchor is checked against the
// current content before any change is staged, so a patch against a stale view
// fails with structured details instead of editing the wrong lines. A Set is
// staged completely in memory before anything is written, and Staged.Commit
// rolls back earlier files when a callback write fails.
package patch

import (
	"errors"
	"fmt"
)

// Anchor identifies a line in the original content by its 1-based line number
// and a two-character base36 hash of the line content.
type Anchor struct {
	Line int    `json:"line"`
	Hash uint16 `json:"hash"`
}

// Hunk replaces Delete lines starting at At.Line with Insert lines. Delete 0
// inserts before At.Line. Insert entries must not contain line breaks.
type Hunk struct {
	At     Anchor   `json:"at"`
	Delete int      `json:"delete"`
	Insert []string `json:"insert,omitempty"`
}

// FilePatch is a set of non-overlapping hunks against one file. All hunks are
// resolved against the original content, not against earlier hunks.
type FilePatch struct {
	Path  string `json:"path"`
	Hunks []Hunk `json:"hunks"`
}

// Set is a multi-file patch applied as one unit.
type Set struct {
	Files []FilePatch `json:"files"`
}

// Stats counts changed lines in a patch.
type Stats struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

// FileResult is one fully staged file in a Staged set.
type FileResult struct {
	Path     string `json:"path"`
	Original []byte `json:"-"`
	Content  []byte `json:"-"`
	Stats    Stats  `json:"stats"`
	Hunks    int    `json:"hunks"`
}

// Staged is the validated, in-memory output of Stage. Nothing is written until
// Commit is called.
type Staged struct {
	Files []FileResult `json:"files"`
}

// WriteFunc replaces a file's contents. Callers usually wrap
// internal/infra/atomicfile.WriteFile.
type WriteFunc func(path string, data []byte) error

// AnchorError reports an anchor that does not match current content. Expected
// and Actual are hashes (in [0, 36*36)); OutOfRange means the anchor line does
// not exist in the current file.
type AnchorError struct {
	Path       string
	Line       int
	Expected   uint16
	Actual     uint16
	Lines      int
	OutOfRange bool
}

func (e *AnchorError) Error() string {
	if e.OutOfRange {
		return fmt.Sprintf("%s: anchor line %d is out of range (file has %d lines; expected hash %s)", e.Path, e.Line, e.Lines, FormatHash(e.Expected))
	}
	return fmt.Sprintf("%s: stale anchor at line %d: expected hash %s, actual hash %s (re-read the file with anchors=true)", e.Path, e.Line, FormatHash(e.Expected), FormatHash(e.Actual))
}

// OverlapError reports two hunks whose line ranges overlap. First and Second
// are zero-based indexes into FilePatch.Hunks.
type OverlapError struct {
	Path   string
	First  int
	Second int
	Line   int
}

func (e *OverlapError) Error() string {
	return fmt.Sprintf("%s: hunks %d and %d overlap at line %d", e.Path, e.First, e.Second, e.Line)
}

// HunkError reports a malformed hunk. Hunk is the zero-based index into
// FilePatch.Hunks.
type HunkError struct {
	Path    string
	Hunk    int
	Message string
}

func (e *HunkError) Error() string {
	return fmt.Sprintf("%s: hunk %d: %s", e.Path, e.Hunk, e.Message)
}

// ErrMixedLineEndings is returned when a file mixes CRLF and LF line endings.
var ErrMixedLineEndings = errors.New("mixed line endings; normalize the file before patching")
