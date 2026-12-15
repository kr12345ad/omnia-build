package shellengine

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSanitizeANSIAndProgress(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"color", "\x1b[31mred\x1b[0m\n", "red\n"},
		{"bold and cursor", "\x1b[1;32mok\x1b[0m \x1b[2Kdone\n", "ok done\n"},
		{"osc title and hyperlink", "\x1b]0;title\x07\x1b]8;;http://example.com\x1b\\link\x1b]8;;\x1b\\", "link"},
		{"cr progress", "10%\r50%\r100%\n", "100%\n"},
		{"cr progress without newline", "working 1%\rworking 42%\rworking 100%", "working 100%"},
		{"crlf", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"trailing cr", "spin\r", "spin"},
		{"mixed lines", "start\n10%\r20%\r30%\nend\n", "start\n30%\nend\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Sanitize(tc.in); got != tc.want {
				t.Fatalf("Sanitize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCollapseRepeatedLines(t *testing.T) {
	in := "same\nsame\nsame\nother\nsame\n"
	want := "same\n... (repeated 3 times)\nother\nsame\n"
	if got, _ := Compact(in, 0); got != want {
		t.Fatalf("Compact() = %q, want %q", got, want)
	}
}

func TestCollapseKeepsNonConsecutiveAndBlankLines(t *testing.T) {
	in := "a\n\n\n\na\nb\nb\n"
	want := "a\n\n\n\na\nb\n... (repeated 2 times)\n"
	if got, _ := Compact(in, 0); got != want {
		t.Fatalf("Compact() = %q, want %q", got, want)
	}
}

func TestFoldStackFrameCycles(t *testing.T) {
	var b strings.Builder
	b.WriteString("Error: boom\n")
	for i := 0; i < 25; i++ {
		b.WriteString("    at rec (/app/a.js:10:5)\n")
		b.WriteString("    at next (/app/b.js:20:9)\n")
	}
	b.WriteString("    at main (/app/main.js:1:1)\n")
	got, _ := Compact(b.String(), 0)
	wantFrames := "... (stack frames repeated 25 times)"
	if !strings.Contains(got, wantFrames) {
		t.Fatalf("expected %q in compacted output:\n%s", wantFrames, got)
	}
	if strings.Count(got, "at rec") != 1 || strings.Count(got, "at next") != 1 {
		t.Fatalf("expected one folded cycle, got:\n%s", got)
	}
	if !strings.Contains(got, "at main") {
		t.Fatalf("expected trailing frame preserved, got:\n%s", got)
	}
}

func TestFoldSingleLineRecursiveFramesWithChangingValues(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "    at rec (0x%x)\n", i)
	}
	got, _ := Compact(b.String(), 0)
	if !strings.Contains(got, "... (stack frames repeated 30 times)") {
		t.Fatalf("expected single-frame recursion folded, got:\n%s", got)
	}
	if strings.Count(got, "at rec") != 1 {
		t.Fatalf("expected one frame kept, got:\n%s", got)
	}
}

func TestFoldGoRecursiveFramesWithChangingArgs(t *testing.T) {
	var b strings.Builder
	b.WriteString("goroutine 1 [running]:\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "main.rec(0x%x)\n", i+1)
		b.WriteString("\t/tmp/main.go:5 +0x1d\n")
	}
	got, _ := Compact(b.String(), 0)
	if !strings.Contains(got, "... (stack frames repeated 40 times)") {
		t.Fatalf("expected folded Go frames, got:\n%s", got)
	}
	if strings.Count(got, "main.rec") != 1 {
		t.Fatalf("expected one Go frame kept, got:\n%s", got)
	}
}

func TestCompactCapsAndPreservesTail(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, "line %04d: some ordinary output text\n", i)
	}
	b.WriteString("FATAL: final error line\n")
	const maxBytes = 1500
	got, truncated := Compact(b.String(), maxBytes)
	if !truncated {
		t.Fatal("expected truncated=true")
	}
	if len(got) > maxBytes {
		t.Fatalf("len(got) = %d, want <= %d", len(got), maxBytes)
	}
	if !strings.Contains(got, "bytes omitted") {
		t.Fatalf("expected omission marker in:\n%s", got)
	}
	if !strings.Contains(got, "FATAL: final error line") {
		t.Fatalf("final error line was lost:\n%s", got)
	}
	if !strings.HasPrefix(got, "line 0000") {
		t.Fatalf("head was lost:\n%s", got)
	}
}

func TestCompactCapKeepsValidUTF8(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "héllo wörld ✓ 日本語 %d\n", i)
	}
	got, truncated := Compact(b.String(), 500)
	if !truncated {
		t.Fatal("expected truncated")
	}
	if len(got) > 500 {
		t.Fatalf("len = %d, want <= 500", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("capped output is not valid UTF-8")
	}
}

func TestCompactNoCap(t *testing.T) {
	got, truncated := Compact("plain\n", 100)
	if got != "plain\n" || truncated {
		t.Fatalf("got (%q, %v), want (plain\\n, false)", got, truncated)
	}
}

func TestFinalizeExitZeroSummaryAndDelta(t *testing.T) {
	res := finalizeResult(DefaultMaxOutputBytes, rawResult{
		command:   "echo hello",
		exitCode:  0,
		stdoutRaw: "hello\n",
	})
	if res.Summary != "ok: 1 line, 6 bytes" {
		t.Fatalf("Summary = %q", res.Summary)
	}
	if res.Delta != "ok: 1 line, 6 bytes\nhello\n" {
		t.Fatalf("Delta = %q", res.Delta)
	}
	if res.Stop != StopCompleted || res.ExitCode != 0 {
		t.Fatalf("unexpected status: %+v", res)
	}
}

func TestFinalizeExitZeroNoOutput(t *testing.T) {
	res := finalizeResult(DefaultMaxOutputBytes, rawResult{command: "true", exitCode: 0})
	if res.Summary != "ok: no output" {
		t.Fatalf("Summary = %q", res.Summary)
	}
	if res.Delta != "ok: no output" {
		t.Fatalf("Delta = %q", res.Delta)
	}
}

func TestFinalizeNonZeroStderrAndContext(t *testing.T) {
	res := finalizeResult(DefaultMaxOutputBytes, rawResult{
		command:   "cat nope",
		exitCode:  2,
		stdoutRaw: "context one\ncontext two\n",
		stderrRaw: "cat: nope: No such file or directory\n",
	})
	if res.Summary != "exit 2: 1 stderr line, 2 stdout lines" {
		t.Fatalf("Summary = %q", res.Summary)
	}
	for _, want := range []string{
		res.Summary,
		"stderr:\ncat: nope: No such file or directory",
		"stdout (last lines):\ncontext one\ncontext two",
	} {
		if !strings.Contains(res.Delta, want) {
			t.Fatalf("Delta missing %q:\n%s", want, res.Delta)
		}
	}
	if res.TimedOut || res.Aborted {
		t.Fatalf("unexpected flags: %+v", res)
	}
}

func TestFinalizeStopReasons(t *testing.T) {
	timeout := finalizeResult(DefaultMaxOutputBytes, rawResult{
		command: "sleep 5", exitCode: 124, stop: StopTimeout, duration: time.Second,
		stdoutRaw: "partial\n",
	})
	if !timeout.TimedOut || !strings.HasPrefix(timeout.Summary, "timeout:") {
		t.Fatalf("timeout result = %+v", timeout)
	}
	if !strings.Contains(timeout.Delta, "partial") {
		t.Fatalf("timeout delta missing partial output: %q", timeout.Delta)
	}

	idle := finalizeResult(DefaultMaxOutputBytes, rawResult{command: "sleep", exitCode: 124, stop: StopIdle})
	if !idle.TimedOut || !strings.HasPrefix(idle.Summary, "idle timeout:") {
		t.Fatalf("idle result = %+v", idle)
	}

	prompt := finalizeResult(DefaultMaxOutputBytes, rawResult{
		command: "rm -i x", exitCode: 130, stop: StopPrompt, prompt: "Overwrite? [y/N]",
		stderrRaw: "Overwrite? [y/N] ",
	})
	if !strings.Contains(prompt.Summary, "Overwrite? [y/N]") || !strings.Contains(prompt.Delta, "Overwrite? [y/N]") {
		t.Fatalf("prompt result = %+v", prompt)
	}

	aborted := finalizeResult(DefaultMaxOutputBytes, rawResult{
		command: "deploy", exitCode: 130, stop: StopAborted, abortReason: "FATAL",
	})
	if !aborted.Aborted || !strings.Contains(aborted.Summary, "FATAL") || !strings.Contains(aborted.Summary, "aborted") {
		t.Fatalf("aborted result = %+v", aborted)
	}
}

func TestFinalizeTruncatedPreservesExitCode(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&b, "warning line %d: something mildly interesting happened\n", i)
	}
	b.WriteString("ERROR: final failure line\n")
	res := finalizeResult(1200, rawResult{
		command: "build", exitCode: 3, stderrRaw: b.String(),
	})
	if res.ExitCode != 3 {
		t.Fatalf("ExitCode = %d, want 3", res.ExitCode)
	}
	if !res.Truncated {
		t.Fatal("expected Truncated")
	}
	if !strings.Contains(res.Delta, "ERROR: final failure line") {
		t.Fatalf("final error line lost:\n%s", res.Delta)
	}
	if len(res.Stderr) > 1200 {
		t.Fatalf("stderr len = %d, want <= 1200", len(res.Stderr))
	}
}

func TestCaptureBufferHeadTail(t *testing.T) {
	c := newCaptureBuffer(100)
	var full []byte
	for i := 0; i < 1000; i++ {
		full = append(full, fmt.Sprintf("%04d\n", i)...)
	}
	n, err := c.Write(full)
	if err != nil || n != len(full) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(full))
	}
	if int(c.total) != len(full) {
		t.Fatalf("total = %d, want %d", c.total, len(full))
	}
	if !c.Truncated() {
		t.Fatal("expected Truncated")
	}
	got := c.String()
	if !strings.HasPrefix(got, "0000\n") {
		t.Fatalf("head missing: %q", got)
	}
	if !strings.HasSuffix(got, "0999\n") {
		t.Fatalf("tail missing: %q", got)
	}
	if !strings.Contains(got, "bytes omitted") {
		t.Fatalf("omission marker missing: %q", got)
	}
}

func TestCaptureBufferSmallNotTruncated(t *testing.T) {
	c := newCaptureBuffer(100)
	_, _ = c.Write([]byte("hello "))
	_, _ = c.Write([]byte("world"))
	if c.Truncated() || c.String() != "hello world" {
		t.Fatalf("got (%q, %v)", c.String(), c.Truncated())
	}
}
