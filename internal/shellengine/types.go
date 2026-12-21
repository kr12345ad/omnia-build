package shellengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/genai-io/san/internal/sandbox"
)

const (
	// MinPoolSize and MaxPoolSize bound the number of warm shells a Pool keeps.
	MinPoolSize     = 2
	MaxPoolSize     = 4
	DefaultPoolSize = MinPoolSize

	// DefaultTimeout is the per-command deadline applied when the caller's
	// context carries no deadline of its own.
	DefaultTimeout = 120 * time.Second

	// DefaultPromptGrace is how long a prompt-looking tail must stay unchanged
	// with the command still running before the watchdog treats it as an
	// interactive prompt and kills the command.
	DefaultPromptGrace = 150 * time.Millisecond

	// DefaultMaxOutputBytes caps compacted stdout and stderr in a Result.
	DefaultMaxOutputBytes = 30000

	// DefaultStreamChunks is how many output chunks a Stream observes when its
	// Window is unset.
	DefaultStreamChunks = 16
)

var (
	// ErrPoolClosed is returned when Run is called on a closed Pool.
	ErrPoolClosed = errors.New("shellengine: pool closed")
	// ErrSessionClosed is returned when Run is called on a closed Session.
	ErrSessionClosed = errors.New("shellengine: session closed")
	// ErrIdleTimeout is returned when the watchdog kills a command for
	// producing no output for IdleTimeout.
	ErrIdleTimeout = errors.New("shellengine: command idle timeout")
	// ErrPromptDetected is returned when the watchdog kills a command that is
	// waiting at an interactive prompt.
	ErrPromptDetected = errors.New("shellengine: interactive prompt detected")
	// ErrAborted is returned when a Stream matcher aborts a command.
	ErrAborted = errors.New("shellengine: command aborted by output matcher")
	// ErrSessionExited is returned when the shell process exits unexpectedly
	// before it can report a command's exit status.
	ErrSessionExited = errors.New("shellengine: shell process exited")
)

// StopReason explains why a command stopped running.
type StopReason string

const (
	// StopCompleted means the command ran to completion; ExitCode is its status.
	StopCompleted StopReason = ""
	// StopTimeout means the command deadline expired.
	StopTimeout StopReason = "timeout"
	// StopIdle means the idle watchdog killed the command.
	StopIdle StopReason = "idle"
	// StopPrompt means the interactive prompt watchdog killed the command.
	StopPrompt StopReason = "prompt"
	// StopAborted means an early-abort Stream matcher cancelled the command.
	StopAborted StopReason = "aborted"
	// StopCanceled means the caller's context was canceled or the session was
	// closed while the command ran.
	StopCanceled StopReason = "canceled"
)

// Config configures a Pool or Session. The zero value is usable: two warm
// sessions, the platform default shell, the current directory, a 120s default
// timeout, prompt detection enabled, fast paths enabled, and resource locks
// enabled.
type Config struct {
	// Shell is the shell executable to start. Empty selects proc.DefaultShell
	// (bash on Unix, the platform shell on Windows).
	Shell string
	// Size is the number of warm sessions in a Pool, clamped to [2, 4].
	// Zero means DefaultPoolSize.
	Size int
	// Dir is the initial working directory. Empty means the process's current
	// directory.
	Dir string
	// Env holds extra environment entries appended after the base environment
	// and the non-interactive defaults (GIT_TERMINAL_PROMPT=0,
	// DEBIAN_FRONTEND=noninteractive, NO_COLOR=1, PAGER=cat, GIT_PAGER=cat).
	Env []string
	// Timeout is the per-command deadline used when ctx has no deadline.
	// Zero means DefaultTimeout; negative disables the default deadline.
	Timeout time.Duration
	// IdleTimeout kills a command after this much output silence. Zero or
	// negative disables idle detection.
	IdleTimeout time.Duration
	// PromptGrace is how long a prompt-looking tail must remain before the
	// command is killed as interactive. Zero means DefaultPromptGrace;
	// negative disables prompt detection.
	PromptGrace time.Duration
	// MaxOutputBytes caps compacted stdout and stderr. Zero means
	// DefaultMaxOutputBytes.
	MaxOutputBytes int
	// DisableFastPath turns off the native read-only command fast paths.
	DisableFastPath bool
	// DisableLocks turns off resource locking in Pool.Run.
	DisableLocks bool
	// Locks shares a lock table between pools or with callers. Nil makes the
	// Pool own a private table.
	Locks *Locks
	// Sandbox confines the persistent shell with the OS sandbox when its mode
	// is not off. A session that cannot be sandboxed fails to start rather
	// than running unconfined.
	Sandbox sandbox.Profile
	// Workspace is the writable root handed to the sandbox in
	// workspace-write mode. Empty leaves only the sandbox's temp paths
	// writable.
	Workspace string
}

// Result is the outcome of one command, whether it ran in a shell or on a Go
// fast path. Stdout and Stderr are compacted and capped. Summary is a one-line
// description; Delta is the exit-code-aware payload: for exit 0 it is the
// summary plus bounded stdout (and any stderr warnings), and for a non-zero
// exit or stopped command it is the summary, stderr, and the tail of stdout as
// relevant context.
type Result struct {
	Command     string
	ExitCode    int
	Stdout      string
	Stderr      string
	Summary     string
	Delta       string
	Stop        StopReason
	Prompt      string
	AbortReason string
	TimedOut    bool
	Aborted     bool
	Truncated   bool
	FastPath    bool
	Duration    time.Duration
	// Cwd is the session's tracked working directory after the command ran.
	Cwd string
}

func firstConfig(configs []Config) Config {
	if len(configs) > 0 {
		return configs[0]
	}
	return Config{}
}

func normalizeConfig(cfg Config) (Config, error) {
	if cfg.Size == 0 {
		cfg.Size = DefaultPoolSize
	}
	if cfg.Size < MinPoolSize {
		cfg.Size = MinPoolSize
	}
	if cfg.Size > MaxPoolSize {
		cfg.Size = MaxPoolSize
	}
	dir := cfg.Dir
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return cfg, fmt.Errorf("shellengine: working directory: %w", err)
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return cfg, fmt.Errorf("shellengine: working directory %q: %w", dir, err)
	}
	cfg.Dir = filepath.Clean(abs)

	switch {
	case cfg.Timeout == 0:
		cfg.Timeout = DefaultTimeout
	case cfg.Timeout < 0:
		cfg.Timeout = 0
	}
	if cfg.IdleTimeout < 0 {
		cfg.IdleTimeout = 0
	}
	switch {
	case cfg.PromptGrace == 0:
		cfg.PromptGrace = DefaultPromptGrace
	case cfg.PromptGrace < 0:
		cfg.PromptGrace = 0
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = DefaultMaxOutputBytes
	}
	cfg.Env = buildEnv(cfg.Env)
	return cfg, nil
}

// buildEnv merges os.Environ with non-interactive defaults and caller extra
// entries, keeping one entry per key with the last value winning.
func buildEnv(extra []string) []string {
	merged := make(map[string]string)
	var order []string
	set := func(kv string) {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return
		}
		if _, seen := merged[key]; !seen {
			order = append(order, key)
		}
		merged[key] = kv
	}
	for _, kv := range os.Environ() {
		set(kv)
	}
	defaults := []string{
		"GIT_TERMINAL_PROMPT=0",
		"DEBIAN_FRONTEND=noninteractive",
		"NO_COLOR=1",
		"PAGER=cat",
		"GIT_PAGER=cat",
	}
	for _, kv := range defaults {
		key, _, _ := strings.Cut(kv, "=")
		if _, exists := merged[key]; !exists {
			set(kv)
		}
	}
	for _, kv := range extra {
		set(kv)
	}
	out := make([]string, 0, len(order))
	for _, key := range order {
		out = append(out, merged[key])
	}
	return out
}

func canceledResult(command string, err error, maxOutput int, dur time.Duration) Result {
	stop := StopCanceled
	code := 130
	if errors.Is(err, context.DeadlineExceeded) {
		stop = StopTimeout
		code = 124
	}
	return finalizeResult(maxOutput, rawResult{
		command:  command,
		exitCode: code,
		stop:     stop,
		duration: dur,
	})
}
