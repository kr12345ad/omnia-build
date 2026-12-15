package verify

import (
	"fmt"
	"strings"
	"sync"
)

const (
	// captureHeadBytes + captureTailBytes bound in-memory command capture while
	// preserving both the first errors and the final failure summary.
	captureHeadBytes = 24 * 1024
	captureTailBytes = 24 * 1024

	// maxOutputBytes and maxOutputLines bound what a result ever carries.
	maxOutputBytes = 8 * 1024
	maxOutputLines = 120
)

// captureBuffer keeps a bounded head and tail of a command's combined output.
type captureBuffer struct {
	mu    sync.Mutex
	head  []byte
	tail  []byte
	total int64
}

func (b *captureBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	if room := captureHeadBytes - len(b.head); room > 0 {
		take := min(room, len(p))
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > 0 {
		b.tail = append(b.tail, p...)
		if len(b.tail) > captureTailBytes {
			b.tail = append([]byte(nil), b.tail[len(b.tail)-captureTailBytes:]...)
		}
	}
	return n, nil
}

// String returns head + omission marker + tail, or the whole output when it fit.
func (b *captureBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.total <= int64(len(b.head)+len(b.tail)) {
		return string(b.head) + string(b.tail)
	}
	omitted := b.total - int64(len(b.head)+len(b.tail))
	return string(b.head) + fmt.Sprintf("\n... [%d bytes omitted] ...\n", omitted) + string(b.tail)
}

func (b *captureBuffer) Total() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *captureBuffer) Omitted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total > int64(len(b.head)+len(b.tail))
}

// boundOutput caps raw to maxLines lines and maxBytes bytes, keeping the head
// and tail with explicit omission markers. It returns whether anything was cut.
func boundOutput(raw string, maxLines, maxBytes int) (string, bool) {
	raw = strings.TrimRight(raw, "\r\n")
	if raw == "" {
		return "", false
	}
	truncated := false
	lines := strings.Split(raw, "\n")
	if len(lines) > maxLines {
		head := maxLines * 2 / 3
		tail := maxLines - head
		omitted := len(lines) - maxLines
		marker := fmt.Sprintf("... (%d lines omitted) ...", omitted)
		kept := make([]string, 0, maxLines+1)
		kept = append(kept, lines[:head]...)
		kept = append(kept, marker)
		kept = append(kept, lines[len(lines)-tail:]...)
		lines = kept
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		const marker = "\n... (truncated) ...\n"
		head := maxBytes * 2 / 3
		tail := maxBytes - head - len(marker)
		if tail < 0 {
			tail = 0
			head = max(0, maxBytes-len(marker))
		}
		// Avoid splitting a UTF-8 rune at either cut.
		head = trimPartialRune(out, head)
		cut := len(out) - tail
		for cut < len(out) && out[cut]&0xc0 == 0x80 {
			cut++
		}
		out = out[:head] + marker + out[cut:]
		truncated = true
	}
	return strings.ToValidUTF8(out, ""), truncated
}

func trimPartialRune(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return n
}

func tailLines(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func headLines(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[:n], "\n")
}
