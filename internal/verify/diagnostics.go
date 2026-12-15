package verify

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxDiagnostics        = 8
	diagnosticRadius      = 5
	maxContextLineLen     = 240
	maxSignatureLen       = 180
	maxSummaryDiagnostics = 3
	maxSummaryTestLines   = 24
)

// diagLineRE matches compiler diagnostics at column 0:
//
//	./main.go:7:2: undefined: foo
//	main.go:7: undefined: foo
//	/abs/path/main.go:7:2: cannot use x ...
var diagLineRE = regexp.MustCompile(`^(.+?\.go):(\d+)(?::(\d+))?: (.+)$`)

// parseDiagnostics extracts Go compiler-style errors from raw command output
// and enriches the first few with nearby source lines and an enclosing
// function/type signature.
func parseDiagnostics(dir, raw string, limit int) []Diagnostic {
	if limit <= 0 {
		return nil
	}
	if limit > maxDiagnostics {
		limit = maxDiagnostics
	}
	seen := map[string]bool{}
	var out []Diagnostic
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		m := diagLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		lineNo, _ := strconv.Atoi(m[2])
		colNo := 0
		if m[3] != "" {
			colNo, _ = strconv.Atoi(m[3])
		}
		path := m[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		path = filepath.Clean(path)
		message := strings.TrimSpace(m[4])
		key := fmt.Sprintf("%s:%d:%d:%s", path, lineNo, colNo, message)
		if seen[key] {
			continue
		}
		seen[key] = true
		d := Diagnostic{
			Path:    displayPath(dir, path),
			Line:    lineNo,
			Column:  colNo,
			Message: message,
		}
		attachContext(&d, path, lineNo)
		out = append(out, d)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func displayPath(dir, path string) string {
	if rel, err := filepath.Rel(dir, path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

// attachContext attaches ±diagnosticRadius lines and the nearest function or
// type signature above lineNo. Failures to read the file leave the diagnostic
// intact without context.
func attachContext(d *Diagnostic, absPath string, lineNo int) {
	data, err := os.ReadFile(absPath)
	if err != nil || lineNo < 1 {
		return
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if lineNo > len(lines) {
		return
	}
	start := max(1, lineNo-diagnosticRadius)
	end := min(len(lines), lineNo+diagnosticRadius)
	for n := start; n <= end; n++ {
		d.Context = append(d.Context, ContextLine{
			Line: n,
			Text: truncateRunes(lines[n-1], maxContextLineLen),
		})
	}
	d.Signature = nearestSignature(lines, lineNo)
}

// nearestSignature scans upward from lineNo for a top-level func or type
// declaration line and returns it without the opening brace.
func nearestSignature(lines []string, lineNo int) string {
	for i := min(lineNo, len(lines)) - 1; i >= 0; i-- {
		line := lines[i]
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		if !strings.HasPrefix(line, "func ") && !strings.HasPrefix(line, "type ") {
			continue
		}
		sig := strings.TrimSpace(line)
		sig = strings.TrimRight(sig, " \t{")
		if sig == "type (" || sig == "func (" {
			continue
		}
		if utf8.RuneCountInString(sig) > maxSignatureLen {
			sig = truncateRunes(sig, maxSignatureLen)
		}
		return sig
	}
	return ""
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit]) + "…"
}

// formatDiagnostic renders one diagnostic for the model-facing summary. When
// withContext is true the ±5 source lines and signature are included.
func formatDiagnostic(d Diagnostic, withContext bool) string {
	loc := d.Path
	if d.Line > 0 {
		loc += ":" + strconv.Itoa(d.Line)
		if d.Column > 0 {
			loc += ":" + strconv.Itoa(d.Column)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", loc, d.Message)
	if !withContext {
		return b.String()
	}
	if d.Signature != "" {
		fmt.Fprintf(&b, "\n    in %s", d.Signature)
	}
	for _, c := range d.Context {
		prefix := "    "
		if c.Line == d.Line {
			prefix = "  > "
		}
		fmt.Fprintf(&b, "\n%s%4d | %s", prefix, c.Line, c.Text)
	}
	return b.String()
}
