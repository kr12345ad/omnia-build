package shellengine

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/genai-io/san/internal/infra/proc"
)

// WatchdogConfig configures hung-command and interactive-prompt detection.
type WatchdogConfig struct {
	// IdleTimeout kills a command after this much output silence. Zero or
	// negative disables idle detection.
	IdleTimeout time.Duration
	// PromptGrace is how long a prompt-looking tail must remain unchanged
	// before the command is killed. Zero means DefaultPromptGrace; negative
	// disables prompt detection.
	PromptGrace time.Duration
}

// Watchdog recognizes idle commands and interactive prompts and terminates
// the offending process group. A Watchdog holds only configuration and is safe
// for concurrent use.
type Watchdog struct {
	idleTimeout time.Duration
	promptGrace time.Duration
}

// NewWatchdog resolves cfg into a watchdog configuration.
func NewWatchdog(cfg WatchdogConfig) *Watchdog {
	idle := cfg.IdleTimeout
	if idle < 0 {
		idle = 0
	}
	grace := cfg.PromptGrace
	switch {
	case grace == 0:
		grace = DefaultPromptGrace
	case grace < 0:
		grace = 0
	}
	return &Watchdog{idleTimeout: idle, promptGrace: grace}
}

// IdleTimeout reports the effective idle timeout; 0 means disabled.
func (w *Watchdog) IdleTimeout() time.Duration {
	if w == nil {
		return 0
	}
	return w.idleTimeout
}

// PromptGrace reports the effective prompt grace period; 0 means disabled.
func (w *Watchdog) PromptGrace() time.Duration {
	if w == nil {
		return DefaultPromptGrace
	}
	return w.promptGrace
}

// Kill terminates cmd's process group/tree with SIGKILL. The command should
// have been started with proc.DetachSession configured (which makes it a new
// session and process-group leader) and proc.StartGroup. It falls back to
// killing the direct process if the group signal fails.
func (w *Watchdog) Kill(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	groupErr := proc.TerminateGroup(cmd, syscall.SIGKILL)
	killErr := cmd.Process.Kill()
	if errors.Is(killErr, os.ErrProcessDone) {
		killErr = nil
	}
	if killErr == nil {
		return nil
	}
	if groupErr != nil {
		return groupErr
	}
	return killErr
}

var promptPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:\[y/n\]|\[yes/no\]|\(y/n\)|\(yes/no\))[?:]?\s*$`),
	regexp.MustCompile(`(?i)\b(?:password|passphrase|passcode)\b[^\n\r]{0,80}:\s*$`),
	regexp.MustCompile(`(?i)\bpin\b[^\n\r]{0,40}:\s*$`),
	regexp.MustCompile(`(?i)^\s*(?:are you sure|do you want to (?:continue|proceed)|continue|proceed|confirm|overwrite|replace)\b[^\n\r?]{0,64}\?\s*(?:\[[^\]]*\])?\s*$`),
	regexp.MustCompile(`(?i)\bpress (?:any key|enter)\b[^\n\r]*$`),
	regexp.MustCompile(`(?i)\benter (?:password|passphrase|pin|username)\b[^\n\r]*:\s*$`),
}

const maxPromptLineRunes = 160

// DetectPrompt reports whether the last line of text looks like an
// interactive prompt waiting for input, returning the trimmed prompt text or
// "". ANSI escapes are ignored. Recognized forms include [y/N], [yes/no],
// (y/n), password/passphrase/PIN prompts, and common "Are you sure? / Proceed?
// / Overwrite?" confirmations.
func DetectPrompt(text string) string {
	return defaultWatchdog.DetectPrompt(text)
}

var defaultWatchdog = NewWatchdog(WatchdogConfig{})

// DetectPrompt reports the interactive prompt at the end of text, or "".
func (w *Watchdog) DetectPrompt(text string) string {
	s := Sanitize(text)
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, "\r\n"); idx >= 0 {
		s = s[idx+1:]
	}
	line := strings.TrimSpace(s)
	if line == "" {
		return ""
	}
	for _, re := range promptPatterns {
		if re.MatchString(line) {
			runes := []rune(line)
			if len(runes) > maxPromptLineRunes {
				line = string(runes[len(runes)-maxPromptLineRunes:])
			}
			return line
		}
	}
	return ""
}
