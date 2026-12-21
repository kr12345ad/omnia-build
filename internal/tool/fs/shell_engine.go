package fs

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/infra/proc"
	"github.com/genai-io/san/internal/sandbox"
	"github.com/genai-io/san/internal/shellengine"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
)

const maxShellEnginePools = 8

type shellEnginePoolEntry struct {
	key      string
	pool     *shellengine.Pool
	lastUsed time.Time
}

var (
	shellEngineLocks = shellengine.NewLocks()
	shellEngineMu    sync.Mutex
	shellEnginePools = map[string]*shellEnginePoolEntry{}
)

func envFingerprint(env []string) uint64 {
	h := fnv.New64a()
	for _, entry := range env {
		_, _ = h.Write([]byte(entry))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

func shellEnginePoolFor(shell proc.Shell, cwd string, env []string, profile sandbox.Profile) (*shellengine.Pool, error) {
	key := fmt.Sprintf("%s\x00%s\x00%x\x00%s\x00%t", shell.Path, cwd, envFingerprint(env), profile.Mode, profile.Network)
	now := time.Now()

	shellEngineMu.Lock()
	if entry := shellEnginePools[key]; entry != nil {
		entry.lastUsed = now
		shellEngineMu.Unlock()
		return entry.pool, nil
	}
	pool, err := shellengine.NewPool(shellengine.Config{
		Shell:          shell.Path,
		Dir:            cwd,
		Env:            env,
		Timeout:        -1, // the tool's context carries the user timeout
		MaxOutputBytes: maxShellOutputBytes,
		Locks:          shellEngineLocks,
		Sandbox:        profile,
		Workspace:      cwd,
	})
	if err != nil {
		shellEngineMu.Unlock()
		return nil, err
	}
	shellEnginePools[key] = &shellEnginePoolEntry{key: key, pool: pool, lastUsed: now}
	var evicted []*shellengine.Pool
	for len(shellEnginePools) > maxShellEnginePools {
		oldestKey := ""
		var oldest time.Time
		for k, entry := range shellEnginePools {
			if oldestKey == "" || entry.lastUsed.Before(oldest) {
				oldestKey, oldest = k, entry.lastUsed
			}
		}
		evicted = append(evicted, shellEnginePools[oldestKey].pool)
		delete(shellEnginePools, oldestKey)
	}
	shellEngineMu.Unlock()
	for _, old := range evicted {
		_ = old.Close()
	}
	return pool, nil
}

// isSimpleShellCommand selects commands the persistent shell engine can run
// without changing shell semantics: one plain command with no pipelines,
// redirection, expansion, substitutions, or control operators.
func isSimpleShellCommand(command string) bool {
	cmd := strings.TrimSpace(command)
	if cmd == "" || len(cmd) > 2000 {
		return false
	}
	if strings.ContainsAny(cmd, "\n\r;|&<>$`(){}") || strings.ContainsRune(cmd, 0) {
		return false
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if strings.Contains(first, "=") {
		return false
	}
	switch first {
	case "cd", "pushd", "popd", "export", "unset", "alias", "unalias", "source", ".",
		"exit", "return", "exec", "set", "shopt", "trap", "wait", "kill", "fg", "bg", "jobs",
		"read", "eval", "sudo", "su", "seq", "printf":
		return false
	}
	return true
}

type shellEngineProgress struct {
	report      tool.BashProgress
	newlines    int
	lines       int
	bytes       int64
	endsNewline bool
	tail        string
	last        time.Time
}

func (p *shellEngineProgress) observe(chunk string) {
	if p == nil || p.report == nil || chunk == "" {
		return
	}
	p.newlines += strings.Count(chunk, "\n")
	p.endsNewline = strings.HasSuffix(chunk, "\n")
	p.bytes += int64(len(chunk))
	p.lines = p.newlines
	if p.bytes > 0 && !p.endsNewline {
		p.lines++
	}
	p.tail = tailString(p.tail+chunk, 4*1024)
	// Always deliver the final-ish chunk when throttling skipped previous
	// updates; tests and the live row rely on the exact running count.
	now := time.Now()
	if !p.last.IsZero() && now.Sub(p.last) < 100*time.Millisecond {
		return
	}
	p.last = now
	p.report(p.lines, p.bytes, p.tail)
}

func tailString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	start := len(s) - max
	for start < len(s) && (s[start]&0xc0) == 0x80 {
		start++
	}
	return s[start:]
}

func (t *ShellTool) executeShellEngine(ctx context.Context, shell proc.Shell, command, description, cwd string, timeout time.Duration, started time.Time, profile sandbox.Profile) (toolresult.ToolResult, bool) {
	env := shellEnv(ctx)
	pool, err := shellEnginePoolFor(shell, cwd, env, profile)
	if err != nil {
		return toolresult.ToolResult{}, false
	}
	var progress *shellEngineProgress
	var stream *shellengine.Stream
	if report := tool.BashProgressFromContext(ctx); report != nil {
		progress = &shellEngineProgress{report: report}
		stream = &shellengine.Stream{Match: func(chunk string) string {
			progress.observe(chunk)
			return ""
		}}
	}
	var (
		res    shellengine.Result
		runErr error
	)
	if stream != nil {
		res, runErr = pool.RunWithStream(ctx, command, stream)
	} else {
		res, runErr = pool.Run(ctx, command)
	}
	duration := time.Since(started)
	if progress != nil && progress.report != nil && (progress.lines > 0 || progress.bytes > 0) {
		progress.report(progress.lines, progress.bytes, progress.tail)
	}

	output := res.Stdout
	errOutput := res.Stderr
	tail := output
	if errOutput != "" {
		if tail != "" && !strings.HasSuffix(tail, "\n") {
			tail += "\n"
		}
		tail += errOutput
	}
	lineCount := countLines(output)
	if errOutput != "" {
		lineCount += countLines(errOutput)
	}

	var resultErr error
	switch {
	case res.Stop == shellengine.StopTimeout || errors.Is(runErr, context.DeadlineExceeded):
		resultErr = context.DeadlineExceeded
	case res.Stop == shellengine.StopPrompt:
		resultErr = fmt.Errorf("interactive prompt detected: %s", res.Prompt)
	case res.Stop == shellengine.StopAborted:
		resultErr = fmt.Errorf("command aborted: %s", res.AbortReason)
	case res.Stop == shellengine.StopCanceled || errors.Is(runErr, context.Canceled):
		if ctx.Err() != nil {
			resultErr = ctx.Err()
		} else {
			resultErr = errors.New("command canceled")
		}
	case runErr != nil:
		resultErr = runErr
	case res.ExitCode != 0:
		resultErr = fmt.Errorf("exit code %d", res.ExitCode)
	}

	newCwd := res.Cwd
	if newCwd == cwd {
		newCwd = ""
	}
	return t.finishedResult(ctx, description, output, errOutput, resultErr, duration, timeout, lineCount, tail, res.Truncated, newCwd), true
}

// finishedResult builds the foreground ToolResult from final output and the
// tracked working directory (which may have changed).
func (t *ShellTool) finishedResult(ctx context.Context, description, output, errOutput string, err error, duration time.Duration, timeout time.Duration, lineCount int, tail string, tailTruncated bool, newCwd string) toolresult.ToolResult {
	fullOutput := output
	if errOutput != "" {
		if fullOutput != "" && !strings.HasSuffix(fullOutput, "\n") {
			fullOutput += "\n"
		}
		fullOutput += errOutput
	}

	truncated := len(fullOutput) > maxShellOutputBytes
	fullOutput = truncateShellOutput(fullOutput)
	retainedTail := toolresult.LastLines(tail, previewTailLines)
	details := toolresult.BashDetails{
		LineCount:     lineCount,
		Tail:          retainedTail,
		TailTruncated: len(retainedTail) < len(tail) || tailTruncated,
	}

	hookResponse := map[string]any{
		"stdout":           truncateShellOutput(output),
		"stderr":           truncateShellOutput(errOutput),
		"interrupted":      ctx.Err() == context.DeadlineExceeded,
		"isImage":          false,
		"noOutputExpected": false,
	}
	if newCwd != "" {
		hookResponse["cwd"] = newCwd
	}

	if err != nil {
		if ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			errorMsg := "command timed out after " + timeout.String() +
				" — if it was waiting for interactive input, re-run with a non-interactive flag (e.g. -y, -m, BatchMode=yes) or supply input inline"
			details.Error = errorMsg
			return toolresult.ToolResult{
				Success:      false,
				Output:       fullOutput,
				Error:        errorMsg,
				Details:      details,
				HookResponse: hookResponse,
				Metadata: toolresult.ResultMetadata{
					Title:     t.Name(),
					Icon:      t.Icon(),
					Subtitle:  "Timeout",
					LineCount: lineCount,
					Duration:  duration,
				},
			}
		}

		errorMsg := err.Error()
		if exitErr, ok := err.(*exec.ExitError); ok {
			errorMsg = fmt.Sprintf("exit code %d", exitErr.ExitCode())
		}
		details.Error = errorMsg

		return toolresult.ToolResult{
			Success:      false,
			Output:       fullOutput,
			Error:        errorMsg,
			Details:      details,
			HookResponse: hookResponse,
			Metadata: toolresult.ResultMetadata{
				Title:     t.Name(),
				Icon:      t.Icon(),
				Subtitle:  "Failed: " + errorMsg,
				LineCount: lineCount,
				Duration:  duration,
			},
		}
	}

	subtitle := "Done"
	if description != "" {
		subtitle = description
	} else if truncated || lineCount > 1 {
		subtitle = fmt.Sprintf("%d lines", lineCount)
		if lineCount == 1 {
			subtitle = "1 line"
		}
		if truncated {
			subtitle += " (truncated)"
		}
	} else if fullOutput != "" {
		firstLine, _, _ := strings.Cut(fullOutput, "\n")
		firstLine = strings.TrimSpace(firstLine)
		chars := 0
		for i := range firstLine {
			if chars == 50 {
				firstLine = firstLine[:i] + "..."
				break
			}
			chars++
		}
		if firstLine != "" {
			subtitle = firstLine
		}
	}

	return toolresult.ToolResult{
		Success:      true,
		Output:       fullOutput,
		Details:      details,
		HookResponse: hookResponse,
		Metadata: toolresult.ResultMetadata{
			Title:     t.Name(),
			Icon:      t.Icon(),
			Subtitle:  subtitle,
			LineCount: lineCount,
			Duration:  duration,
		},
	}
}

func canUseShellEngine(shell proc.Shell, command string) bool {
	if shell.Kind == proc.ShellPowerShell {
		return false
	}
	return isSimpleShellCommand(command)
}
