package patch

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Apply validates every anchor in file against content, rejects overlapping
// hunks, and returns the patched content without touching the original slice.
// Line endings, mixed-ending rejection, and final-newline behavior are
// preserved from content.
func Apply(content []byte, file FilePatch) ([]byte, Stats, error) {
	if len(file.Hunks) == 0 {
		return append([]byte(nil), content...), Stats{}, nil
	}
	for i, h := range file.Hunks {
		if err := validateHunk(file.Path, i, h); err != nil {
			return nil, Stats{}, err
		}
	}
	lines, eol, finalNewline, err := splitContent(content)
	if err != nil {
		return nil, Stats{}, fmt.Errorf("%s: %w", file.Path, err)
	}
	for _, h := range file.Hunks {
		line := h.At.Line
		if line > len(lines) {
			return nil, Stats{}, &AnchorError{
				Path:       file.Path,
				Line:       line,
				Expected:   h.At.Hash,
				Lines:      len(lines),
				OutOfRange: true,
			}
		}
		actual := HashLine(lines[line-1])
		if actual != h.At.Hash {
			return nil, Stats{}, &AnchorError{
				Path:     file.Path,
				Line:     line,
				Expected: h.At.Hash,
				Actual:   actual,
				Lines:    len(lines),
			}
		}
	}
	if err := checkOverlaps(file); err != nil {
		return nil, Stats{}, err
	}

	order := make([]int, len(file.Hunks))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return file.Hunks[order[a]].At.Line < file.Hunks[order[b]].At.Line
	})

	var stats Stats
	out := make([]string, 0, len(lines)+8)
	cursor := 0
	for _, idx := range order {
		h := file.Hunks[idx]
		start := h.At.Line - 1
		out = append(out, lines[cursor:start]...)
		out = append(out, h.Insert...)
		cursor = start + h.Delete
		stats.Added += len(h.Insert)
		stats.Removed += h.Delete
	}
	out = append(out, lines[cursor:]...)
	return joinContent(out, eol, finalNewline), stats, nil
}

func validateHunk(path string, index int, h Hunk) error {
	if h.At.Line < 1 {
		return &HunkError{Path: path, Hunk: index, Message: "at.line must be >= 1"}
	}
	if h.At.Hash >= hashMod {
		return &HunkError{Path: path, Hunk: index, Message: "at.hash is out of range"}
	}
	if h.Delete < 0 {
		return &HunkError{Path: path, Hunk: index, Message: "delete must be >= 0"}
	}
	if h.Delete == 0 && len(h.Insert) == 0 {
		return &HunkError{Path: path, Hunk: index, Message: "does nothing (delete 0 with no insert lines)"}
	}
	for i, line := range h.Insert {
		if strings.ContainsAny(line, "\r\n") {
			return &HunkError{Path: path, Hunk: index, Message: fmt.Sprintf("insert[%d] must be a single line without line breaks", i)}
		}
	}
	return nil
}

func checkOverlaps(file FilePatch) error {
	for i := 0; i < len(file.Hunks); i++ {
		a := file.Hunks[i]
		aEnd := a.At.Line + a.Delete
		for j := i + 1; j < len(file.Hunks); j++ {
			b := file.Hunks[j]
			bEnd := b.At.Line + b.Delete
			if a.At.Line == b.At.Line {
				return &OverlapError{Path: file.Path, First: i, Second: j, Line: a.At.Line}
			}
			switch {
			case a.Delete > 0 && b.Delete > 0:
				if a.At.Line < bEnd && b.At.Line < aEnd {
					return &OverlapError{Path: file.Path, First: i, Second: j, Line: max(a.At.Line, b.At.Line)}
				}
			case a.Delete > 0 && b.Delete == 0:
				if b.At.Line > a.At.Line && b.At.Line < aEnd {
					return &OverlapError{Path: file.Path, First: i, Second: j, Line: b.At.Line}
				}
			case a.Delete == 0 && b.Delete > 0:
				if a.At.Line > b.At.Line && a.At.Line < bEnd {
					return &OverlapError{Path: file.Path, First: i, Second: j, Line: a.At.Line}
				}
			}
		}
	}
	return nil
}

// splitContent breaks content into logical lines without terminators, detects
// the single line-ending style, and reports whether content ended with a
// newline. Mixed CRLF/LF content is rejected.
func splitContent(content []byte) (lines []string, eol string, finalNewline bool, err error) {
	s := string(content)
	if s == "" {
		return nil, "\n", false, nil
	}
	crlf := strings.Contains(s, "\r\n")
	if crlf && strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		return nil, "", false, ErrMixedLineEndings
	}
	eol = "\n"
	if crlf {
		eol = "\r\n"
	}
	finalNewline = strings.HasSuffix(s, "\n")
	body := s
	if finalNewline {
		body = strings.TrimSuffix(body, eol)
	}
	if body == "" {
		if finalNewline {
			return []string{""}, eol, true, nil
		}
		return nil, eol, false, nil
	}
	return strings.Split(body, eol), eol, finalNewline, nil
}

func joinContent(lines []string, eol string, finalNewline bool) []byte {
	if len(lines) == 0 {
		return []byte{}
	}
	s := strings.Join(lines, eol)
	if finalNewline {
		s += eol
	}
	return []byte(s)
}

// Stage validates and applies every FilePatch in set completely in memory.
// files maps exact patch paths to their current content. If any file fails,
// Stage returns an error and no staged output; the input map is never modified.
func Stage(files map[string][]byte, set Set) (*Staged, error) {
	if len(set.Files) == 0 {
		return nil, errors.New("patch contains no files")
	}
	seen := make(map[string]bool, len(set.Files))
	staged := &Staged{Files: make([]FileResult, 0, len(set.Files))}
	for _, fp := range set.Files {
		if fp.Path == "" {
			return nil, errors.New("patch file path is empty")
		}
		if seen[fp.Path] {
			return nil, fmt.Errorf("duplicate file in patch: %s", fp.Path)
		}
		seen[fp.Path] = true
		if len(fp.Hunks) == 0 {
			return nil, fmt.Errorf("%s: patch has no hunks", fp.Path)
		}
		content, ok := files[fp.Path]
		if !ok {
			return nil, fmt.Errorf("file not found: %s", fp.Path)
		}
		out, stats, err := Apply(content, fp)
		if err != nil {
			return nil, err
		}
		staged.Files = append(staged.Files, FileResult{
			Path:     fp.Path,
			Original: append([]byte(nil), content...),
			Content:  out,
			Stats:    stats,
			Hunks:    len(fp.Hunks),
		})
	}
	return staged, nil
}

// Commit writes every staged file through write in order. If a write fails,
// files already written are restored to their original contents with the same
// callback; rollback failures are joined into the returned error.
func (s *Staged) Commit(write WriteFunc) error {
	if s == nil {
		return nil
	}
	if write == nil {
		return errors.New("patch: nil write callback")
	}
	for i := range s.Files {
		f := &s.Files[i]
		if err := write(f.Path, f.Content); err != nil {
			var rollbackErrs []error
			for j := i - 1; j >= 0; j-- {
				prev := &s.Files[j]
				if rerr := write(prev.Path, prev.Original); rerr != nil {
					rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback %s: %w", prev.Path, rerr))
				}
			}
			if len(rollbackErrs) > 0 {
				return errors.Join(append([]error{fmt.Errorf("write %s: %w", f.Path, err)}, rollbackErrs...)...)
			}
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}
