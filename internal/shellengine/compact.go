package shellengine

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Sanitize removes ANSI escape sequences and resolves carriage-return progress
// overwrites, normalizing CRLF to LF. For a line containing '\r' overwrites,
// only the last non-empty segment is kept (for example "10%\r50%\r100%" becomes
// "100%").
func Sanitize(text string) string {
	text = stripANSI(text)
	if text == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(text))
	start := 0
	for i := 0; i <= len(text); i++ {
		if i != len(text) && text[i] != '\n' {
			continue
		}
		line := text[start:i]
		if strings.HasSuffix(line, "\r") {
			line = line[:len(line)-1]
		}
		if strings.ContainsRune(line, '\r') {
			parts := strings.Split(line, "\r")
			chosen := ""
			for j := len(parts) - 1; j >= 0; j-- {
				if parts[j] != "" {
					chosen = parts[j]
					break
				}
			}
			line = chosen
		}
		b.WriteString(line)
		if i < len(text) {
			b.WriteByte('\n')
		}
		start = i + 1
	}
	return b.String()
}

// stripANSI removes ANSI CSI, OSC, DCS/APC/PM/SOS and short escape sequences.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[': // CSI: parameters/intermediates until a final byte 0x40..0x7e
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
		case ']', 'P', 'X', '^', '_': // OSC / DCS / SOS / PM / APC: until BEL or ST
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					j++
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j += 2
					break
				}
				j++
			}
			i = j
		case '(', ')', '*', '+', '-', '.', '/':
			// Character set designation: ESC + designator + final byte.
			i += 3
		default:
			// Two-byte escape (ESC =, ESC M, ESC 7, ...).
			i += 2
		}
	}
	return b.String()
}

// Compact sanitizes text, collapses repeated lines and stack-trace frame
// cycles, and caps the result to maxBytes (<=0 means DefaultMaxOutputBytes).
// When capping, the beginning and end are kept so the final error lines
// survive, and an omission marker is inserted between them. The bool reports
// whether capping truncated the output.
func Compact(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	s := Sanitize(text)
	if s == "" {
		return "", false
	}
	s = collapseLines(s)
	return capText(s, maxBytes)
}

// collapseLines folds consecutive identical non-empty lines into one line plus
// a "... (repeated N times)" marker (N is the total run length), and folds
// repeated cycles of stack-trace frame lines (2..6 line periods, 3+ repeats).
func collapseLines(s string) string {
	trailingNewline := strings.HasSuffix(s, "\n")
	body := strings.TrimSuffix(s, "\n")
	lines := strings.Split(body, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if period, repeats, ok := foldFrameCycle(lines, i); ok {
			out = append(out, lines[i:i+period]...)
			out = append(out, fmt.Sprintf("... (stack frames repeated %d times)", repeats))
			i += period * repeats
			continue
		}
		line := lines[i]
		run := 1
		for i+run < len(lines) && lines[i+run] == line {
			run++
		}
		if line != "" && run > 1 {
			out = append(out, line, fmt.Sprintf("... (repeated %d times)", run))
			i += run
			continue
		}
		out = append(out, line)
		i++
	}
	result := strings.Join(out, "\n")
	if trailingNewline {
		result += "\n"
	}
	return result
}

var (
	goFrameFuncRE = regexp.MustCompile(`^[A-Za-z_$][\w.$<>/*-]*\(.*\)$`)
	frameNumRE    = regexp.MustCompile(`0x[0-9a-fA-F]+|\b\d+\b`)
)

// foldFrameCycle looks for a 2..6 line stack-frame cycle starting at lines[i]
// repeated at least three times consecutively. Comparison uses a normalized
// frame key so recursive Go frames that differ only in argument or offset
// values still fold.
func foldFrameCycle(lines []string, i int) (period, repeats int, ok bool) {
	if len(lines)-i < 3 || !isStackFrameLine(lines[i]) {
		return 0, 0, false
	}
	// Single-frame recursion where consecutive frames differ only in numeric
	// arguments/offsets; raw-identical runs are left to collapseLines so they
	// get the generic "(repeated N times)" marker.
	key := frameKey(lines[i])
	count := 1
	for i+count < len(lines) && isStackFrameLine(lines[i+count]) && frameKey(lines[i+count]) == key {
		count++
	}
	if count >= 3 {
		identical := true
		for k := 1; k < count; k++ {
			if lines[i+k] != lines[i] {
				identical = false
				break
			}
		}
		if !identical {
			return 1, count, true
		}
		return 0, 0, false
	}
	if len(lines)-i < 6 {
		return 0, 0, false
	}
	for p := 2; p <= 6 && i+p*3 <= len(lines); p++ {
		block := lines[i : i+p]
		keys := make([]string, p)
		for k, line := range block {
			if !isStackFrameLine(line) {
				return 0, 0, false
			}
			keys[k] = frameKey(line)
		}
		count := 1
		for i+(count+1)*p <= len(lines) {
			matched := true
			for k := 0; k < p; k++ {
				if frameKey(lines[i+count*p+k]) != keys[k] {
					matched = false
					break
				}
			}
			if !matched {
				break
			}
			count++
		}
		if count >= 3 {
			// Leave runs of raw-identical lines to the generic collapser.
			allIdentical := true
			for k := i + 1; k < i+p*count; k++ {
				if lines[k] != lines[i] {
					allIdentical = false
					break
				}
			}
			if !allIdentical {
				return p, count, true
			}
		}
	}
	return 0, 0, false
}

func isStackFrameLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	switch {
	case strings.HasPrefix(t, "at "):
		return true
	case strings.Contains(t, ".go:"):
		return true
	case strings.HasPrefix(t, `File "`) && strings.Contains(t, `", line `):
		return true
	case strings.HasPrefix(t, "#") && len(t) > 1 && t[1] >= '0' && t[1] <= '9':
		return true
	case goFrameFuncRE.MatchString(t):
		return true
	default:
		return false
	}
}

func frameKey(line string) string {
	t := strings.TrimSpace(line)
	return frameNumRE.ReplaceAllString(t, "N")
}

func capText(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	const template = "\n... (%d bytes omitted) ...\n"
	// Reserve space for the widest possible marker so the final string always
	// fits within maxBytes.
	placeholder := len(fmt.Sprintf(template, len(s)))
	budget := maxBytes - placeholder
	if budget < 2 {
		return safeTail(s, maxBytes), true
	}
	headBudget := budget / 3
	tailBudget := budget - headBudget

	headEnd := headBudget
	if headEnd > len(s) {
		headEnd = len(s)
	}
	// Prefer cutting the head at a line boundary.
	if idx := strings.LastIndexByte(s[:headEnd], '\n'); idx >= 0 {
		headEnd = idx + 1
	} else {
		headEnd = runeFloor(s, headEnd)
	}
	head := s[:headEnd]

	tailStart := len(s) - tailBudget
	if tailStart < headEnd {
		tailStart = headEnd
	}
	tail := s[tailStart:]
	// Prefer starting the tail at a line boundary.
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 && idx+1 < len(tail) {
		tail = tail[idx+1:]
	} else {
		tail = tail[runeCeil(tail, 0):]
	}

	omitted := len(s) - len(head) - len(tail)
	if omitted < 0 {
		omitted = 0
	}
	out := head + fmt.Sprintf(template, omitted) + tail
	if len(out) > maxBytes {
		// Marker shrank or boundaries were unexpectedly tight; keep the tail.
		return safeTail(out, maxBytes), true
	}
	return out, true
}

// runeFloor returns the largest index <= i that begins a UTF-8 rune.
func runeFloor(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// runeCeil returns the smallest index >= i that begins a UTF-8 rune.
func runeCeil(s string, i int) int {
	if i < 0 {
		i = 0
	}
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
}

func safeTail(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func countOutputLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(s, "\n"), "\n") + 1
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// rawResult is the pre-compaction outcome of a command.
type rawResult struct {
	command      string
	exitCode     int
	stdoutRaw    string
	stderrRaw    string
	stop         StopReason
	prompt       string
	abortReason  string
	fastPath     bool
	duration     time.Duration
	rawTruncated bool
}

// finalizeResult compacts raw output and builds the exit-code-aware summary
// and delta shared by the shell and fast paths.
func finalizeResult(maxOutput int, raw rawResult) Result {
	stdout, stdoutTruncated := Compact(raw.stdoutRaw, maxOutput)
	stderr, stderrTruncated := Compact(raw.stderrRaw, maxOutput)
	res := Result{
		Command:     raw.command,
		ExitCode:    raw.exitCode,
		Stdout:      stdout,
		Stderr:      stderr,
		Stop:        raw.stop,
		Prompt:      raw.prompt,
		AbortReason: raw.abortReason,
		TimedOut:    raw.stop == StopTimeout || raw.stop == StopIdle,
		Aborted:     raw.stop == StopAborted,
		Truncated:   raw.rawTruncated || stdoutTruncated || stderrTruncated,
		FastPath:    raw.fastPath,
		Duration:    raw.duration,
	}

	outLines := countOutputLines(stdout)
	outBytes := len(stdout)
	errLines := countOutputLines(stderr)
	truncNote := ""
	if res.Truncated {
		truncNote = " (truncated)"
	}

	switch raw.stop {
	case StopTimeout:
		res.Summary = "timeout: command exceeded its deadline"
	case StopIdle:
		res.Summary = "idle timeout: command produced no output"
	case StopPrompt:
		res.Summary = "interactive prompt detected: " + raw.prompt
	case StopAborted:
		res.Summary = "aborted: " + raw.abortReason
	case StopCanceled:
		res.Summary = "canceled"
	case StopCompleted:
		if raw.exitCode == 0 {
			switch {
			case outLines == 0 && errLines == 0:
				res.Summary = "ok: no output"
			default:
				res.Summary = fmt.Sprintf("ok: %s, %d bytes", plural(outLines, "line"), outBytes)
				if errLines > 0 {
					res.Summary += ", " + plural(errLines, "stderr line")
				}
				res.Summary += truncNote
			}
		} else {
			res.Summary = fmt.Sprintf("exit %d: %s, %s%s", raw.exitCode, plural(errLines, "stderr line"), plural(outLines, "stdout line"), truncNote)
		}
	}

	var b strings.Builder
	b.WriteString(res.Summary)
	if raw.stop == StopCompleted && raw.exitCode == 0 {
		if stdout != "" {
			b.WriteByte('\n')
			b.WriteString(stdout)
		}
		if stderr != "" {
			b.WriteString("\nstderr:\n")
			b.WriteString(stderr)
		}
	} else {
		if stderr != "" {
			b.WriteString("\nstderr:\n")
			b.WriteString(stderr)
		} else if raw.stop == StopCompleted {
			b.WriteString("\nstderr: (empty)")
		}
		if tail := tailLines(stdout, 20, 4000); tail != "" {
			b.WriteString("\nstdout (last lines):\n")
			b.WriteString(tail)
			if !strings.HasSuffix(tail, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	res.Delta = b.String()
	return res
}

// tailLines returns the last maxLines lines of s, bounded to maxBytes while
// keeping the true end (the final error/context lines).
func tailLines(s string, maxLines, maxBytes int) string {
	if s == "" {
		return ""
	}
	trimmed := strings.TrimSuffix(s, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := strings.Join(lines, "\n")
	if maxBytes > 0 && len(out) > maxBytes {
		cut := len(out) - maxBytes
		if idx := strings.IndexByte(out[cut:], '\n'); idx >= 0 && cut+idx+1 < len(out) {
			out = out[cut+idx+1:]
		} else {
			out = safeTail(out, maxBytes)
		}
	}
	return out
}
