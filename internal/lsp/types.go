// Package lsp is a small Language Server Protocol client for Omnia Build.
//
// It speaks JSON-RPC 2.0 over stdio to language servers such as gopls, keeps
// one warm server per workspace root, exposes diagnostics, definitions,
// references, hover and document symbols, and can automatically attach
// diagnostics after file-writing tools modify code.
package lsp

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrServerUnavailable means no configured server binary exists for a file.
	ErrServerUnavailable = errors.New("lsp: no server available for file")
	// ErrNoProject means auto-diagnostics skipped a file without a language
	// project marker (go.mod, package.json, etc.).
	ErrNoProject = errors.New("lsp: no project root marker found")
	// ErrClientClosed means the language server process has stopped.
	ErrClientClosed = errors.New("lsp: client closed")
)

// ServerConfig describes one language server process.
type ServerConfig struct {
	Command    string
	Args       []string
	LanguageID string
}

// Diagnostic is one reported problem, with 1-based line and column numbers.
type Diagnostic struct {
	Path      string
	Line      int
	Column    int
	EndLine   int
	EndColumn int
	Severity  int // 1 error, 2 warning, 3 info, 4 hint
	Message   string
	Source    string
	Code      string
}

// SeverityLabel returns a short human label for a diagnostic severity.
func (d Diagnostic) SeverityLabel() string {
	switch d.Severity {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	case 4:
		return "hint"
	default:
		return "diagnostic"
	}
}

// Location is a source range returned by definition/reference queries.
type Location struct {
	Path      string
	Line      int
	Column    int
	EndLine   int
	EndColumn int
}

// Symbol is a document symbol returned by textDocument/documentSymbol.
type Symbol struct {
	Name      string
	Kind      string
	Detail    string
	Line      int
	Column    int
	EndLine   int
	EndColumn int
	Children  []Symbol
}

// FormatDiagnostics renders diagnostics compactly for tool output. Paths are
// shortened relative to base when base is non-empty.
func FormatDiagnostics(diags []Diagnostic, base string) string {
	if len(diags) == 0 {
		return ""
	}
	sorted := append([]Diagnostic(nil), diags...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Path != sorted[j].Path {
			return sorted[i].Path < sorted[j].Path
		}
		if sorted[i].Line != sorted[j].Line {
			return sorted[i].Line < sorted[j].Line
		}
		if sorted[i].Column != sorted[j].Column {
			return sorted[i].Column < sorted[j].Column
		}
		return sorted[i].Message < sorted[j].Message
	})
	var b strings.Builder
	b.WriteString("LSP diagnostics:\n")
	for i, d := range sorted {
		if i >= 40 {
			fmt.Fprintf(&b, "... (%d more diagnostics)\n", len(sorted)-i)
			break
		}
		path := d.Path
		if base != "" {
			if rel, err := relPath(base, d.Path); err == nil && rel != "" {
				path = rel
			}
		}
		line := d.Line
		if line <= 0 {
			line = 1
		}
		col := d.Column
		if col <= 0 {
			col = 1
		}
		fmt.Fprintf(&b, "%s:%d:%d: %s: %s\n", path, line, col, d.SeverityLabel(), strings.TrimSpace(d.Message))
	}
	return strings.TrimRight(b.String(), "\n")
}
