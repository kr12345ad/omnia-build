// Package lsp registers the LSP tool: on-demand language-server queries for
// diagnostics, definitions, references, hover, and document symbols.
package lsp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/lsp"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
)

const (
	ToolName       = "LSP"
	ToolIcon       = "🔍"
	defaultTimeout = 10 * time.Second
)

// Tool queries a live language server.
type Tool struct{}

func (t *Tool) Name() string { return ToolName }
func (t *Tool) Description() string {
	return "Query language-server diagnostics, definitions, references, hover, or symbols"
}
func (t *Tool) Icon() string { return ToolIcon }

func (t *Tool) Schema() core.ToolSchema {
	return core.ToolSchema{
		Name: ToolName,
		Description: `Query the live language server (gopls for Go; other installed servers by extension).

- diagnostics: report compiler/type errors and warnings for file_path
- definition: jump to the definition at line/column
- references: find every reference to the symbol at line/column
- hover: read the type/doc hover text at line/column
- symbols: list the document's symbol outline
- Writing code with Write/Edit/Patch already runs diagnostics automatically; use this tool for deeper navigation or to re-check a file.`,
		Definition: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"diagnostics", "definition", "references", "hover", "symbols"},
					"description": "Language-server query to run.",
				},
				"file_path": map[string]any{
					"type":        "string",
					"description": "Source file path (relative paths resolve from the session working directory).",
				},
				"line": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "1-based line for definition, references, or hover.",
				},
				"column": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "1-based column for definition, references, or hover.",
				},
				"include_declaration": map[string]any{
					"type":        "boolean",
					"description": "Include the declaration itself in references (default true).",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Optional query timeout in milliseconds (default 10000).",
				},
			},
			"required": []string{"action", "file_path"},
		},
	}
}

func (t *Tool) Execute(ctx context.Context, params map[string]any, cwd string) toolresult.ToolResult {
	start := time.Now()
	action := strings.ToLower(strings.TrimSpace(tool.GetString(params, "action")))
	rawPath := strings.TrimSpace(tool.GetString(params, "file_path"))
	if action == "" {
		return toolresult.NewErrorResult(ToolName, "action is required")
	}
	if rawPath == "" {
		return toolresult.NewErrorResult(ToolName, "file_path is required")
	}
	filePath := rawPath
	if !filepath.IsAbs(filePath) {
		filePath = filepath.Join(cwd, filePath)
	}
	filePath = filepath.Clean(filePath)
	if _, err := os.Stat(filePath); err != nil {
		return toolresult.NewErrorResult(ToolName, "file not found: "+filePath)
	}
	timeout := defaultTimeout
	if ms := tool.GetInt(params, "timeout_ms", 0); ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}
	line := tool.GetInt(params, "line", 1)
	if line < 1 {
		line = 1
	}
	column := tool.GetInt(params, "column", 1)
	if column < 1 {
		column = 1
	}
	includeDecl := tool.GetBool(params, "include_declaration")
	if _, exists := params["include_declaration"]; !exists {
		includeDecl = true
	}

	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	manager := lsp.Default()

	var (
		output string
		err    error
	)
	switch action {
	case "diagnostics":
		var diags []lsp.Diagnostic
		diags, err = manager.Diagnostics(queryCtx, filePath)
		if err == nil {
			if len(diags) == 0 {
				output = "No diagnostics."
			} else {
				output = lsp.FormatDiagnostics(diags, cwd)
			}
		}
	case "definition":
		var locs []lsp.Location
		locs, err = manager.Definition(queryCtx, filePath, line, column)
		if err == nil {
			output = lsp.FormatLocations(locs, cwd)
		}
	case "references":
		var locs []lsp.Location
		locs, err = manager.References(queryCtx, filePath, line, column, includeDecl)
		if err == nil {
			output = lsp.FormatLocations(locs, cwd)
		}
	case "hover":
		output, err = manager.Hover(queryCtx, filePath, line, column)
		if err == nil && strings.TrimSpace(output) == "" {
			output = "No hover information."
		}
	case "symbols":
		var symbols []lsp.Symbol
		symbols, err = manager.DocumentSymbols(queryCtx, filePath)
		if err == nil {
			if len(symbols) == 0 {
				output = "No symbols."
			} else {
				output = lsp.FormatSymbols(symbols, 0)
			}
		}
	default:
		return toolresult.NewErrorResult(ToolName, fmt.Sprintf("unknown action %q (want diagnostics, definition, references, hover, or symbols)", action))
	}

	metadata := toolresult.ResultMetadata{
		Title:    ToolName,
		Icon:     ToolIcon,
		Subtitle: filePath + " · " + action,
		Duration: time.Since(start),
	}
	if err != nil {
		if errors.Is(err, lsp.ErrServerUnavailable) {
			return toolresult.ToolResult{
				Success:  false,
				Error:    fmt.Sprintf("No language server is installed for %s", filepath.Base(filePath)),
				Metadata: metadata,
			}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return toolresult.ToolResult{
				Success:  false,
				Error:    fmt.Sprintf("Language server timed out after %s", timeout),
				Metadata: metadata,
			}
		}
		return toolresult.ToolResult{
			Success:  false,
			Error:    err.Error(),
			Metadata: metadata,
		}
	}
	return toolresult.ToolResult{
		Success:  true,
		Output:   output,
		Metadata: metadata,
	}
}

func init() {
	tool.Register(&Tool{})
}
