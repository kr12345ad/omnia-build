package fs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/genai-io/san/internal/infra/proc"
	"github.com/genai-io/san/internal/shellengine"
	"github.com/genai-io/san/internal/tool/toolresult"
)

// maxShellBatchCommands is the hard cap for the Bash tool's commands batch.
// The same number is the maximum number of shells running at once.
const maxShellBatchCommands = 20

// parseShellBatchCommands extracts the optional commands array. A call uses
// either command or commands, never both.
func parseShellBatchCommands(params map[string]any) ([]string, error) {
	raw, exists := params["commands"]
	if !exists || raw == nil {
		return nil, nil
	}
	var commands []string
	switch value := raw.(type) {
	case []string:
		commands = append(commands, value...)
	case []any:
		commands = make([]string, 0, len(value))
		for i, item := range value {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("commands[%d] must be a string", i)
			}
			commands = append(commands, s)
		}
	default:
		return nil, fmt.Errorf("commands must be an array of strings")
	}
	if len(commands) == 0 {
		return nil, fmt.Errorf("commands must be a non-empty array")
	}
	if len(commands) > maxShellBatchCommands {
		return nil, fmt.Errorf("commands may contain at most %d commands (got %d)", maxShellBatchCommands, len(commands))
	}
	for i, command := range commands {
		if strings.TrimSpace(command) == "" {
			return nil, fmt.Errorf("commands[%d] must not be empty", i)
		}
	}
	if rawCmd, ok := params["command"]; ok && rawCmd != nil {
		if s, _ := rawCmd.(string); strings.TrimSpace(s) != "" {
			return nil, errors.New("provide either command or commands, not both")
		}
	}
	return commands, nil
}

type shellBatchItem struct {
	Index       int
	Command     string
	Stdout      string
	Stderr      string
	ExitCode    int
	Stop        shellengine.StopReason
	Prompt      string
	AbortReason string
	Err         error
	Duration    time.Duration
}

func (r shellBatchItem) failed() bool {
	return r.Err != nil || r.ExitCode != 0 || (r.Stop != "" && r.Stop != shellengine.StopCompleted)
}

func (r shellBatchItem) status() string {
	switch {
	case r.Stop == shellengine.StopTimeout || errors.Is(r.Err, context.DeadlineExceeded):
		return "timeout"
	case r.Stop == shellengine.StopPrompt:
		return "interactive prompt: " + r.Prompt
	case r.Stop == shellengine.StopAborted:
		return "aborted: " + r.AbortReason
	case r.Stop == shellengine.StopCanceled || errors.Is(r.Err, context.Canceled):
		return "canceled"
	case r.Err != nil:
		return r.Err.Error()
	case r.ExitCode != 0:
		return fmt.Sprintf("exit code %d", r.ExitCode)
	default:
		return "exit 0"
	}
}

func truncateBatchText(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n... (output truncated)"
}

func (t *ShellTool) executeShellBatch(ctx context.Context, shell proc.Shell, commands []string, description, cwd string, timeout time.Duration, started time.Time) toolresult.ToolResult {
	profile := shellSandbox(ctx)
	if err := requireSandbox(profile); err != nil {
		return toolresult.NewErrorResult(t.Name(), err.Error())
	}
	results := make([]shellBatchItem, len(commands))
	sem := make(chan struct{}, min(len(commands), maxShellBatchCommands))
	env := shellEnv(ctx)
	var wg sync.WaitGroup
	for i, command := range commands {
		wg.Add(1)
		go func(index int, cmd string) {
			defer wg.Done()
			item := shellBatchItem{Index: index, Command: cmd}
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				item.Err = ctx.Err()
				item.Stop = shellengine.StopCanceled
				results[index] = item
				return
			}
			defer func() { <-sem }()
			itemStart := time.Now()
			sess, err := shellengine.NewSession(shellengine.Config{
				Shell:          shell.Path,
				Dir:            cwd,
				Env:            env,
				Timeout:        -1,
				MaxOutputBytes: maxShellOutputBytes,
				Sandbox:        profile,
				Workspace:      cwd,
			})
			if err != nil {
				item.Err = err
				item.Duration = time.Since(itemStart)
				results[index] = item
				return
			}
			defer sess.Close()
			res, runErr := sess.Run(ctx, cmd)
			item.Stdout = res.Stdout
			item.Stderr = res.Stderr
			item.ExitCode = res.ExitCode
			item.Stop = res.Stop
			item.Prompt = res.Prompt
			item.AbortReason = res.AbortReason
			item.Err = runErr
			item.Duration = time.Since(itemStart)
			results[index] = item
		}(i, command)
	}
	wg.Wait()
	return t.formatShellBatch(ctx, description, commands, results, timeout, time.Since(started))
}

func (t *ShellTool) formatShellBatch(ctx context.Context, description string, commands []string, results []shellBatchItem, timeout, duration time.Duration) toolresult.ToolResult {
	failed := 0
	totalLines := 0
	var allOut, allErr strings.Builder
	for _, item := range results {
		if item.failed() {
			failed++
		}
		if item.Stdout != "" {
			allOut.WriteString(item.Stdout)
			if !strings.HasSuffix(item.Stdout, "\n") {
				allOut.WriteByte('\n')
			}
			totalLines += countLines(item.Stdout)
		}
		if item.Stderr != "" {
			allErr.WriteString(item.Stderr)
			if !strings.HasSuffix(item.Stderr, "\n") {
				allErr.WriteByte('\n')
			}
			totalLines += countLines(item.Stderr)
		}
	}
	itemLimit := maxShellOutputBytes / max(1, len(results))
	if itemLimit < 1200 {
		itemLimit = 1200
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Batch: %d command(s) · %d ok · %d failed\n", len(results), len(results)-failed, failed)
	for _, item := range results {
		fmt.Fprintf(&b, "\n[%d/%d] %s\n", item.Index+1, len(results), item.Command)
		body := item.Stdout
		if item.Stderr != "" {
			if body != "" && !strings.HasSuffix(body, "\n") {
				body += "\n"
			}
			body += item.Stderr
		}
		if strings.TrimSpace(body) == "" {
			b.WriteString("(no output)\n")
		} else {
			b.WriteString(truncateBatchText(strings.TrimRight(body, "\n"), itemLimit))
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "— %s (%s)\n", item.status(), item.Duration.Round(time.Millisecond))
	}
	output := strings.TrimRight(b.String(), "\n")

	subtitle := description
	if subtitle == "" {
		if failed == 0 {
			subtitle = fmt.Sprintf("%d commands completed", len(results))
		} else {
			subtitle = fmt.Sprintf("%d commands · %d failed", len(results), failed)
		}
	}
	errMsg := ""
	if failed > 0 {
		errMsg = fmt.Sprintf("%d of %d commands failed", failed, len(results))
	}
	meta := toolresult.ResultMetadata{
		Title:     t.Name(),
		Icon:      t.Icon(),
		Subtitle:  subtitle,
		LineCount: totalLines,
		ItemCount: len(results),
		Duration:  duration,
	}
	details := toolresult.BashDetails{
		Error:     errMsg,
		LineCount: totalLines,
		Tail:      toolresult.LastLines(output, previewTailLines),
	}
	hookResponse := map[string]any{
		"stdout":           truncateShellOutput(allOut.String()),
		"stderr":           truncateShellOutput(allErr.String()),
		"interrupted":      ctx.Err() == context.DeadlineExceeded,
		"isImage":          false,
		"noOutputExpected": false,
	}
	batchHook := make([]any, 0, len(results))
	for _, item := range results {
		entry := map[string]any{
			"command":  item.Command,
			"exitCode": item.ExitCode,
			"status":   item.status(),
			"stdout":   truncateShellOutput(item.Stdout),
			"stderr":   truncateShellOutput(item.Stderr),
		}
		if item.Err != nil && item.ExitCode == 0 && item.Stop == "" {
			entry["error"] = item.Err.Error()
		}
		batchHook = append(batchHook, entry)
	}
	hookResponse["batch"] = batchHook

	if failed > 0 {
		return toolresult.ToolResult{
			Success:      false,
			Output:       output,
			Error:        errMsg,
			Details:      details,
			HookResponse: hookResponse,
			Metadata:     meta,
		}
	}
	return toolresult.ToolResult{
		Success:      true,
		Output:       output,
		Details:      details,
		HookResponse: hookResponse,
		Metadata:     meta,
	}
}
