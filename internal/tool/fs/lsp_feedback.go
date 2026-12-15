package fs

import (
	"context"
	"strings"

	"github.com/genai-io/san/internal/lsp"
	"github.com/genai-io/san/internal/tool/toolresult"
)

// withAutoLSP appends live language-server diagnostics after a successful
// code-writing tool call. It is best-effort: missing servers, files outside a
// language project, and timeouts never fail the write.
func withAutoLSP(ctx context.Context, cwd string, paths []string, res toolresult.ToolResult) toolresult.ToolResult {
	if !res.Success || len(paths) == 0 {
		return res
	}
	block := lsp.Default().AutoDiagnose(ctx, cwd, paths)
	if block == "" {
		return res
	}
	if strings.TrimSpace(res.Output) == "" {
		res.Output = block
	} else {
		res.Output = strings.TrimRight(res.Output, "\n") + "\n\n" + block
	}
	return res
}
