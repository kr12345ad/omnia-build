package codeintel

import (
	"fmt"
	"os"
	"strings"
	"unicode"
)

const autoFullMaxTokens = 500

// EstimateTokens approximates the token count of text. It counts identifier or
// number runs (splitting long runs), and each non-space punctuation rune as one
// token. The result is deterministic and intended for budgeting, not billing.
func EstimateTokens(text string) int {
	tokens := 0
	wordLen := 0
	flush := func() {
		if wordLen > 0 {
			tokens += 1 + (wordLen-1)/8
			wordLen = 0
		}
	}
	for _, r := range text {
		switch {
		case isWordRune(r):
			wordLen++
		case unicode.IsSpace(r):
			flush()
		default:
			flush()
			tokens++
		}
	}
	flush()
	return tokens
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func budgetMarker(maxTokens int) string {
	return fmt.Sprintf("// … [truncated at %d-token budget]", maxTokens)
}

// prefixWithinTokens returns the longest prefix of s whose token estimate is at
// most limit. It works on runes, never bytes.
func prefixWithinTokens(s string, limit int) string {
	if limit <= 0 || s == "" {
		return ""
	}
	if EstimateTokens(s) <= limit {
		return s
	}
	rs := []rune(s)
	lo, hi := 0, len(rs)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if EstimateTokens(string(rs[:mid])) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(rs[:lo])
}

// applyTokenBudget bounds text by whole lines when possible and appends a
// deterministic truncation marker otherwise.
func applyTokenBudget(text string, maxTokens int) (string, bool) {
	text = strings.TrimRight(text, "\n")
	if maxTokens <= 0 || EstimateTokens(text) <= maxTokens {
		return text, false
	}
	marker := budgetMarker(maxTokens)
	limit := maxTokens - EstimateTokens(marker)
	if limit < 0 {
		limit = 0
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	used := 0
	for _, line := range lines {
		cost := EstimateTokens(line)
		if used+cost <= limit {
			kept = append(kept, line)
			used += cost
			continue
		}
		if len(kept) == 0 && limit > 0 {
			if partial := prefixWithinTokens(line, limit); partial != "" {
				kept = append(kept, partial)
			}
		}
		break
	}
	var b strings.Builder
	if len(kept) > 0 {
		b.WriteString(strings.Join(kept, "\n"))
		b.WriteByte('\n')
	}
	b.WriteString(marker)
	out := b.String()
	if EstimateTokens(out) > maxTokens {
		out = "// …"
		if EstimateTokens(out) > maxTokens {
			out = ""
		}
	}
	return out, true
}

// boundLines returns bounded text for raw lines starting at startLine, the
// 1-based line number of the last emitted source line (0 when none), and
// whether truncation occurred.
func boundLines(lines []string, startLine, maxTokens int) (string, int, bool) {
	if len(lines) == 0 {
		return "", 0, false
	}
	full := strings.Join(lines, "\n")
	if maxTokens <= 0 || EstimateTokens(full) <= maxTokens {
		return full, startLine + len(lines) - 1, false
	}
	marker := budgetMarker(maxTokens)
	limit := maxTokens - EstimateTokens(marker)
	if limit < 0 {
		limit = 0
	}
	kept := make([]string, 0, len(lines))
	used := 0
	for _, line := range lines {
		cost := EstimateTokens(line)
		if used+cost <= limit {
			kept = append(kept, line)
			used += cost
			continue
		}
		if len(kept) == 0 && limit > 0 {
			if partial := prefixWithinTokens(line, limit); partial != "" {
				kept = append(kept, partial)
			}
		}
		break
	}
	var b strings.Builder
	if len(kept) > 0 {
		b.WriteString(strings.Join(kept, "\n"))
		b.WriteByte('\n')
	}
	b.WriteString(marker)
	out := b.String()
	if EstimateTokens(out) > maxTokens {
		out = "// …"
		if EstimateTokens(out) > maxTokens {
			out = ""
		}
	}
	endLine := 0
	if len(kept) > 0 {
		endLine = startLine + len(kept) - 1
	}
	return out, endLine, true
}

func joinNotes(notes ...string) string {
	parts := make([]string, 0, len(notes))
	for _, n := range notes {
		if n = strings.TrimSpace(n); n != "" {
			parts = append(parts, n)
		}
	}
	return strings.Join(parts, "; ")
}

// Select returns bounded, deterministic text for path according to mode.
//
// Auto resolves to symbol when symbol is non-empty, range when startLine or
// endLine is set, skeleton for Go files over AutoFullMaxLines lines (or roughly
// autoFullMaxTokens tokens), and full otherwise. Non-Go paths return a result
// with Unsupported set and explanatory Text, never a fake skeleton. Missing
// symbols return an error wrapping ErrSymbolNotFound.
func Select(path string, mode ReadMode, symbol string, startLine, endLine int) (Selection, error) {
	if mode == "" {
		mode = ModeAuto
	}
	switch mode {
	case ModeAuto, ModeSkeleton, ModeSymbol, ModeRange, ModeFull:
	default:
		return Selection{}, fmt.Errorf("codeintel: invalid read mode %q", mode)
	}

	sel := Selection{Path: path, Mode: mode}
	if !isGoPath(path) {
		sel.Unsupported = true
		sel.Text = fmt.Sprintf("unsupported: not a Go source file: %s", displayPath(path))
		sel.Tokens = EstimateTokens(sel.Text)
		sel.Note = "unsupported: codeintel only handles .go files"
		return sel, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Selection{}, err
	}
	pf, err := parseSource(displayPath(path), data)
	if err != nil {
		return Selection{}, fmt.Errorf("codeintel: parse %s: %w", displayPath(path), err)
	}

	resolved := mode
	if resolved == ModeAuto {
		switch {
		case strings.TrimSpace(symbol) != "":
			resolved = ModeSymbol
		case startLine > 0 || endLine > 0:
			resolved = ModeRange
		case len(pf.lines) > AutoFullMaxLines || EstimateTokens(string(data)) > autoFullMaxTokens:
			resolved = ModeSkeleton
		default:
			resolved = ModeFull
		}
	}
	sel.Mode = resolved

	switch resolved {
	case ModeSkeleton:
		bounded, truncated := applyTokenBudget(skeletonText(pf), MaxSelectTokens)
		sel.Text = bounded
		sel.StartLine = 1
		sel.EndLine = len(pf.lines)
		sel.Truncated = truncated
		if truncated {
			sel.Note = fmt.Sprintf("truncated to fit %d-token budget", MaxSelectTokens)
		}

	case ModeSymbol:
		if strings.TrimSpace(symbol) == "" {
			return Selection{}, fmt.Errorf("codeintel: symbol mode requires a symbol name")
		}
		res, err := sliceFile(path, pf, symbol)
		if err != nil {
			return Selection{}, err
		}
		bounded, truncated := applyTokenBudget(res.text, MaxSelectTokens)
		sel.Text = bounded
		sel.StartLine = res.startLine
		sel.EndLine = res.endLine
		sel.Truncated = truncated || res.omitted
		var notes []string
		if res.note != "" {
			notes = append(notes, res.note)
		}
		if truncated {
			notes = append(notes, fmt.Sprintf("truncated to fit %d-token budget", MaxSelectTokens))
		}
		sel.Note = joinNotes(notes...)

	case ModeRange:
		if len(pf.lines) == 0 {
			sel.Note = "file has no lines"
			break
		}
		if startLine < 0 {
			startLine = 0
		}
		if endLine < 0 {
			return Selection{}, fmt.Errorf("codeintel: invalid line range %d-%d", startLine, endLine)
		}
		start := startLine
		if start <= 0 {
			start = 1
		}
		if endLine > 0 && endLine < start {
			return Selection{}, fmt.Errorf("codeintel: invalid line range %d-%d", startLine, endLine)
		}
		if start > len(pf.lines) {
			sel.Note = fmt.Sprintf("start line %d is beyond end of file (%d lines)", start, len(pf.lines))
			break
		}
		end := endLine
		if end <= 0 || end > len(pf.lines) {
			end = len(pf.lines)
		}
		text, emittedEnd, truncated := boundLines(pf.lines[start-1:end], start, MaxSelectTokens)
		sel.Text = text
		sel.StartLine = start
		sel.EndLine = emittedEnd
		sel.Truncated = truncated
		if truncated {
			sel.Note = fmt.Sprintf("truncated to fit %d-token budget", MaxSelectTokens)
		}

	case ModeFull:
		if len(pf.lines) == 0 {
			sel.Note = "file has no lines"
			break
		}
		text, emittedEnd, truncated := boundLines(pf.lines, 1, MaxSelectTokens)
		sel.Text = text
		sel.StartLine = 1
		sel.EndLine = emittedEnd
		sel.Truncated = truncated
		if truncated {
			sel.Note = fmt.Sprintf("truncated to fit %d-token budget", MaxSelectTokens)
		}
	}

	sel.Tokens = EstimateTokens(sel.Text)
	return sel, nil
}
