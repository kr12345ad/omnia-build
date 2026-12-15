package shellengine

import "fmt"

// captureBuffer retains at most its configured limit of raw bytes while still
// counting every byte written. The first half is kept in head; once full, the
// remaining writes flow through a fixed-size ring so the tail (where error
// lines live) is preserved without unbounded memory.
type captureBuffer struct {
	headCap int
	tailCap int
	head    []byte
	tail    []byte
	tailPos int
	tailLen int
	total   int64
}

// rawCaptureLimit is the raw retention budget per stream before compaction. It
// is deliberately larger than the compacted cap so multi-line context and tail
// error lines survive after ANSI stripping, collapsing, and capping.
func rawCaptureLimit(maxOutput int) int {
	if maxOutput <= 0 {
		maxOutput = DefaultMaxOutputBytes
	}
	limit := maxOutput * 8
	if limit < 256*1024 {
		limit = 256 * 1024
	}
	if limit > 4*1024*1024 {
		limit = 4 * 1024 * 1024
	}
	return limit
}

func newCaptureBuffer(limit int) *captureBuffer {
	if limit < 2 {
		limit = 2
	}
	headCap := limit / 2
	return &captureBuffer{headCap: headCap, tailCap: limit - headCap}
}

func (c *captureBuffer) Write(p []byte) (int, error) {
	n := len(p)
	c.total += int64(n)
	if len(c.head) < c.headCap {
		take := min(c.headCap-len(c.head), len(p))
		c.head = append(c.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > 0 {
		if c.tail == nil {
			c.tail = make([]byte, c.tailCap)
		}
		if len(p) > len(c.tail) {
			p = p[len(p)-len(c.tail):]
		}
		for _, b := range p {
			c.tail[c.tailPos] = b
			c.tailPos = (c.tailPos + 1) % len(c.tail)
			if c.tailLen < len(c.tail) {
				c.tailLen++
			}
		}
	}
	return n, nil
}

func (c *captureBuffer) tailBytes() []byte {
	if c.tail == nil || c.tailLen == 0 {
		return nil
	}
	if c.tailLen < len(c.tail) {
		return c.tail[:c.tailLen]
	}
	out := make([]byte, 0, len(c.tail))
	out = append(out, c.tail[c.tailPos:]...)
	out = append(out, c.tail[:c.tailPos]...)
	return out
}

// String returns the retained bytes, inserting an omission marker between the
// head and tail when the stream outgrew the retention budget.
func (c *captureBuffer) String() string {
	total := int(c.total)
	if total <= c.headCap {
		return string(c.head)
	}
	tail := c.tailBytes()
	if total <= c.headCap+c.tailCap {
		return string(c.head) + string(tail)
	}
	headStr := string(c.head)
	tailStr := string(tail)
	// Cut on line boundaries so the omission marker does not sit inside a line.
	if idx := lastIndexByte(headStr, '\n'); idx >= 0 {
		headStr = headStr[:idx+1]
	}
	if idx := firstIndexByte(tailStr, '\n'); idx >= 0 && idx+1 < len(tailStr) {
		tailStr = tailStr[idx+1:]
	}
	omitted := total - len(headStr) - len(tailStr)
	if omitted < 0 {
		omitted = 0
	}
	var b []byte
	b = append(b, headStr...)
	if len(headStr) > 0 && headStr[len(headStr)-1] != '\n' {
		b = append(b, '\n')
	}
	b = append(b, fmt.Sprintf("... (%d bytes omitted) ...\n", omitted)...)
	b = append(b, tailStr...)
	return string(b)
}

func (c *captureBuffer) Truncated() bool {
	return c.total > int64(c.headCap+c.tailCap)
}

func lastIndexByte(s string, b byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == b {
			return i
		}
	}
	return -1
}

func firstIndexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
