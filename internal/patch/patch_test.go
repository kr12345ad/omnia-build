package patch

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func anchor(t *testing.T, content []byte, line int, lineText string) Anchor {
	t.Helper()
	_ = content
	return Anchor{Line: line, Hash: HashLine(lineText)}
}

func linesOf(content string) []string {
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

func TestAnchorFormatParseRoundTrip(t *testing.T) {
	for h := 0; h < hashMod; h++ {
		formatted := FormatHash(uint16(h))
		if len(formatted) != 2 {
			t.Fatalf("FormatHash(%d) = %q, want 2 chars", h, formatted)
		}
		a := Anchor{Line: 1 + h, Hash: uint16(h)}
		text := FormatAnchor(a)
		if text != fmt.Sprintf("%d:%s", a.Line, formatted) {
			t.Fatalf("FormatAnchor(%+v) = %q", a, text)
		}
		got, err := ParseAnchor(text)
		if err != nil {
			t.Fatalf("ParseAnchor(%q): %v", text, err)
		}
		if got != a {
			t.Fatalf("ParseAnchor(%q) = %+v, want %+v", text, got, a)
		}
	}
	for _, bad := range []string{"", "1", ":ab", "0:ab", "-1:ab", "1:a", "1:abc", "1:AB", "1:a_", "1:2:3", "x:ab", "1: ab"} {
		if got, err := ParseAnchor(bad); err == nil {
			t.Errorf("ParseAnchor(%q) succeeded with %+v, want error", bad, got)
		}
	}
}

func TestHashLineDeterministicAndStable(t *testing.T) {
	a := HashLine("package main")
	if a != HashLine("package main") {
		t.Fatal("HashLine is not deterministic")
	}
	if a >= hashMod {
		t.Fatalf("HashLine out of range: %d", a)
	}
	if HashLine("package main") == HashLine("package pain") {
		t.Log("unexpected collision in sample pair")
	}
	if HashLine("") != HashLine("") {
		t.Fatal("HashLine(\"\") not deterministic")
	}
	// Pin the FNV-1a modulo 36^2 output so a hash change cannot silently
	// invalidate every anchor produced by older sessions.
	if got := FormatHash(HashLine("package main")); got != FormatHash(fnv1aMod("package main")) {
		t.Fatalf("stable hash drift: %q", got)
	}
}

func fnv1aMod(s string) uint16 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return uint16(h % hashMod)
}

func TestHashCollisionStillAnchorsByLine(t *testing.T) {
	// Find two distinct line texts with the same two-character hash. This is
	// expected with only 1296 hash values; line number plus hash still pins
	// the anchor to one line, and stale checks compare the line's own hash.
	byHash := map[uint16]string{}
	var left, right string
	for i := 0; i < 100000 && right == ""; i++ {
		candidate := fmt.Sprintf("line-%d", i)
		h := HashLine(candidate)
		if prev, ok := byHash[h]; ok && prev != candidate {
			left, right = prev, candidate
			break
		}
		byHash[h] = candidate
	}
	if right == "" {
		t.Fatal("failed to find a hash collision in sample space")
	}
	content := []byte(left + "\n" + right + "\n")
	shared := HashLine(left)
	if HashLine(right) != shared {
		t.Fatal("test pair does not collide")
	}
	// Both anchors parse and apply against their respective lines even though
	// the hash is shared.
	got, stats, err := Apply(content, FilePatch{
		Path: "collide.txt",
		Hunks: []Hunk{
			{At: Anchor{Line: 1, Hash: shared}, Delete: 1, Insert: []string{"ONE"}},
			{At: Anchor{Line: 2, Hash: shared}, Delete: 1, Insert: []string{"TWO"}},
		},
	})
	if err != nil {
		t.Fatalf("Apply collision pair: %v", err)
	}
	if string(got) != "ONE\nTWO\n" || stats.Added != 2 || stats.Removed != 2 {
		t.Fatalf("Apply collision pair = %q, stats %+v", got, stats)
	}
	// Line number is still part of the anchor: line 3 does not exist.
	_, _, err = Apply(content, FilePatch{
		Path:  "collide.txt",
		Hunks: []Hunk{{At: Anchor{Line: 3, Hash: shared}, Delete: 1, Insert: []string{"THREE"}}},
	})
	var anchorErr *AnchorError
	if !errors.As(err, &anchorErr) || !anchorErr.OutOfRange || anchorErr.Line != 3 {
		t.Fatalf("expected out-of-range AnchorError, got %v", err)
	}
}

func TestApplyInsertDeleteAndOrdering(t *testing.T) {
	content := []byte("a\nb\nc\nd\ne\n")
	// Hunks intentionally out of order: replace b, delete d-e and append one
	// line by rewriting e.
	got, stats, err := Apply(content, FilePatch{
		Path: "f.txt",
		Hunks: []Hunk{
			{At: Anchor{Line: 4, Hash: HashLine("d")}, Delete: 2, Insert: []string{"D", "E", "F"}},
			{At: Anchor{Line: 2, Hash: HashLine("b")}, Delete: 1, Insert: []string{"B"}},
			{At: Anchor{Line: 1, Hash: HashLine("a")}, Delete: 0, Insert: []string{"zero"}},
		},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := "zero\na\nB\nc\nD\nE\nF\n"
	if string(got) != want {
		t.Fatalf("Apply = %q, want %q", got, want)
	}
	if stats.Added != 5 || stats.Removed != 3 {
		t.Fatalf("stats = %+v, want added 5 removed 3", stats)
	}
	if string(content) != "a\nb\nc\nd\ne\n" {
		t.Fatal("Apply mutated input content")
	}
}

func TestApplyStaleAnchorDetails(t *testing.T) {
	content := []byte("alpha\nbravo\ncharlie\n")
	_, _, err := Apply(content, FilePatch{
		Path: "notes.txt",
		Hunks: []Hunk{{
			At:     Anchor{Line: 2, Hash: HashLine("BRAVO")},
			Delete: 1,
			Insert: []string{"B"},
		}},
	})
	var anchorErr *AnchorError
	if !errors.As(err, &anchorErr) {
		t.Fatalf("error = %v, want *AnchorError", err)
	}
	if anchorErr.Path != "notes.txt" || anchorErr.Line != 2 || anchorErr.OutOfRange {
		t.Fatalf("AnchorError = %+v", anchorErr)
	}
	if anchorErr.Expected != HashLine("BRAVO") || anchorErr.Actual != HashLine("bravo") {
		t.Fatalf("hash details = expected %s actual %s", FormatHash(anchorErr.Expected), FormatHash(anchorErr.Actual))
	}
	if msg := anchorErr.Error(); !strings.Contains(msg, "line 2") || !strings.Contains(msg, FormatHash(HashLine("bravo"))) {
		t.Fatalf("message = %q", msg)
	}

	_, _, err = Apply(content, FilePatch{
		Path:  "notes.txt",
		Hunks: []Hunk{{At: Anchor{Line: 9, Hash: HashLine("x")}, Delete: 1}},
	})
	if !errors.As(err, &anchorErr) || !anchorErr.OutOfRange || anchorErr.Line != 9 || anchorErr.Lines != 3 {
		t.Fatalf("expected out-of-range error, got %v (%+v)", err, anchorErr)
	}
}

func TestApplyOverlappingHunks(t *testing.T) {
	content := []byte("1\n2\n3\n4\n5\n")
	cases := []struct {
		name      string
		hunks     []Hunk
		wantFirst int
		wantSec   int
	}{
		{
			name: "deletion ranges overlap",
			hunks: []Hunk{
				{At: anchor(t, content, 2, "2"), Delete: 2, Insert: []string{"x"}},
				{At: anchor(t, content, 3, "3"), Delete: 2, Insert: []string{"y"}},
			},
			wantFirst: 0, wantSec: 1,
		},
		{
			name: "same start line",
			hunks: []Hunk{
				{At: anchor(t, content, 2, "2"), Delete: 0, Insert: []string{"x"}},
				{At: anchor(t, content, 2, "2"), Delete: 1, Insert: []string{"y"}},
			},
			wantFirst: 0, wantSec: 1,
		},
		{
			name: "two insertions same point",
			hunks: []Hunk{
				{At: anchor(t, content, 4, "4"), Delete: 0, Insert: []string{"x"}},
				{At: anchor(t, content, 4, "4"), Delete: 0, Insert: []string{"y"}},
			},
			wantFirst: 0, wantSec: 1,
		},
		{
			name: "insertion inside deletion",
			hunks: []Hunk{
				{At: anchor(t, content, 2, "2"), Delete: 3, Insert: []string{"y"}},
				{At: anchor(t, content, 3, "3"), Delete: 0, Insert: []string{"x"}},
			},
			wantFirst: 0, wantSec: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := Apply(content, FilePatch{Path: "ov.txt", Hunks: tc.hunks})
			var overlap *OverlapError
			if !errors.As(err, &overlap) {
				t.Fatalf("error = %v, want *OverlapError", err)
			}
			if overlap.First != tc.wantFirst || overlap.Second != tc.wantSec {
				t.Fatalf("OverlapError = %+v", overlap)
			}
		})
	}

	// Adjacent hunks (including insertion at the end of a deletion) are fine.
	got, _, err := Apply(content, FilePatch{
		Path: "adjacent.txt",
		Hunks: []Hunk{
			{At: anchor(t, content, 2, "2"), Delete: 2, Insert: []string{"X"}},
			{At: anchor(t, content, 4, "4"), Delete: 0, Insert: []string{"before-four"}},
		},
	})
	if err != nil {
		t.Fatalf("adjacent hunks rejected: %v", err)
	}
	if string(got) != "1\nX\nbefore-four\n4\n5\n" {
		t.Fatalf("adjacent result = %q", got)
	}
}

func TestApplyPreservesCRLF(t *testing.T) {
	content := []byte("one\r\ntwo\r\nthree\r\n")
	got, _, err := Apply(content, FilePatch{
		Path: "win.txt",
		Hunks: []Hunk{{
			At:     Anchor{Line: 2, Hash: HashLine("two")},
			Delete: 1,
			Insert: []string{"TWO", "extra"},
		}},
	})
	if err != nil {
		t.Fatalf("Apply CRLF: %v", err)
	}
	want := "one\r\nTWO\r\nextra\r\nthree\r\n"
	if string(got) != want {
		t.Fatalf("CRLF result = %q, want %q", got, want)
	}
	// CRLF anchor hashes exclude the line ending.
	if HashLine("two") != HashLine("two\r") {
		if _, _, err := Apply(content, FilePatch{
			Path:  "win.txt",
			Hunks: []Hunk{{At: Anchor{Line: 2, Hash: HashLine("two\r")}, Delete: 1}},
		}); err == nil {
			t.Fatal("anchor hashing CRLF must not match line content without CR")
		}
	}
}

func TestApplyPreservesFinalNewlineBehavior(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		hunks   func() []Hunk
		want    string
	}{
		{
			name:    "no final newline stays missing",
			content: "a\nb\nc",
			hunks: func() []Hunk {
				return []Hunk{{At: Anchor{Line: 3, Hash: HashLine("c")}, Delete: 1, Insert: []string{"c", "d"}}}
			},
			want: "a\nb\nc\nd",
		},
		{
			name:    "final newline stays present",
			content: "a\nb\nc\n",
			hunks: func() []Hunk {
				return []Hunk{{At: Anchor{Line: 3, Hash: HashLine("c")}, Delete: 1, Insert: []string{"c", "d"}}}
			},
			want: "a\nb\nc\nd\n",
		},
		{
			name:    "no final newline CRLF",
			content: "a\r\nb\r\nc",
			hunks: func() []Hunk {
				return []Hunk{{At: Anchor{Line: 2, Hash: HashLine("b")}, Delete: 1, Insert: []string{"B"}}}
			},
			want: "a\r\nB\r\nc",
		},
		{
			name:    "delete all lines yields empty",
			content: "only\n",
			hunks: func() []Hunk {
				return []Hunk{{At: Anchor{Line: 1, Hash: HashLine("only")}, Delete: 1}}
			},
			want: "",
		},
		{
			name:    "single line no newline replaced",
			content: "only",
			hunks: func() []Hunk {
				return []Hunk{{At: Anchor{Line: 1, Hash: HashLine("only")}, Delete: 1, Insert: []string{"new"}}}
			},
			want: "new",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := Apply([]byte(tc.content), FilePatch{Path: "nl.txt", Hunks: tc.hunks()})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApplyRejectsMixedLineEndingsAndBadHunks(t *testing.T) {
	_, _, err := Apply([]byte("a\r\nb\nc\r\n"), FilePatch{
		Path:  "mixed.txt",
		Hunks: []Hunk{{At: Anchor{Line: 1, Hash: HashLine("a")}, Delete: 1, Insert: []string{"x"}}},
	})
	if !errors.Is(err, ErrMixedLineEndings) {
		t.Fatalf("mixed endings error = %v, want ErrMixedLineEndings", err)
	}
	var hunkErr *HunkError
	cases := [][]Hunk{
		{{At: Anchor{Line: 0, Hash: HashLine("a")}, Delete: 1}},
		{{At: Anchor{Line: 1, Hash: HashLine("a")}, Delete: -1}},
		{{At: Anchor{Line: 1, Hash: HashLine("a")}}},
		{{At: Anchor{Line: 1, Hash: HashLine("a")}, Delete: 0, Insert: []string{"x\ny"}}},
		{{At: Anchor{Line: 1, Hash: HashLine("a")}, Delete: 0, Insert: []string{"x\ry"}}},
		{{At: Anchor{Line: 1, Hash: hashMod}, Delete: 1}},
	}
	for i, hunks := range cases {
		_, _, err := Apply([]byte("a\n"), FilePatch{Path: "bad.txt", Hunks: hunks})
		if !errors.As(err, &hunkErr) {
			t.Errorf("case %d: error = %v, want *HunkError", i, err)
		}
	}
}

func TestStageMultiFileAtomicAndCommitRollback(t *testing.T) {
	files := map[string][]byte{
		"/w/a.txt": []byte("a1\na2\n"),
		"/w/b.txt": []byte("b1\nb2\n"),
	}
	set := Set{Files: []FilePatch{
		{Path: "/w/a.txt", Hunks: []Hunk{{At: Anchor{Line: 1, Hash: HashLine("a1")}, Delete: 1, Insert: []string{"A1"}}}},
		{Path: "/w/b.txt", Hunks: []Hunk{{At: Anchor{Line: 2, Hash: HashLine("b2")}, Delete: 1, Insert: []string{"B2"}}}},
	}}
	staged, err := Stage(files, set)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if len(staged.Files) != 2 {
		t.Fatalf("staged files = %d", len(staged.Files))
	}
	// Staging does not mutate the source map.
	if string(files["/w/a.txt"]) != "a1\na2\n" || string(files["/w/b.txt"]) != "b1\nb2\n" {
		t.Fatal("Stage mutated input files")
	}

	// Success path commits both files.
	disk := map[string][]byte{}
	for k, v := range files {
		disk[k] = append([]byte(nil), v...)
	}
	if err := staged.Commit(func(path string, data []byte) error {
		disk[path] = append([]byte(nil), data...)
		return nil
	}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if string(disk["/w/a.txt"]) != "A1\na2\n" || string(disk["/w/b.txt"]) != "b1\nB2\n" {
		t.Fatalf("committed disk = %q / %q", disk["/w/a.txt"], disk["/w/b.txt"])
	}

	// Failure on the second write rolls the first file back in memory.
	rollbackDisk := map[string][]byte{}
	for k, v := range files {
		rollbackDisk[k] = append([]byte(nil), v...)
	}
	writes := 0
	err = staged.Commit(func(path string, data []byte) error {
		writes++
		if path == "/w/b.txt" && string(data) == "b1\nB2\n" {
			return errors.New("disk full")
		}
		rollbackDisk[path] = append([]byte(nil), data...)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Commit error = %v, want disk full", err)
	}
	if string(rollbackDisk["/w/a.txt"]) != "a1\na2\n" {
		t.Fatalf("a.txt not rolled back: %q", rollbackDisk["/w/a.txt"])
	}
	if string(rollbackDisk["/w/b.txt"]) != "b1\nb2\n" {
		t.Fatalf("b.txt changed on failed commit: %q", rollbackDisk["/w/b.txt"])
	}
	if writes != 3 { // write a, fail b, rollback a
		t.Fatalf("writes = %d, want 3", writes)
	}

	// A stale anchor in the second file stages nothing at all.
	badSet := Set{Files: []FilePatch{
		set.Files[0],
		{Path: "/w/b.txt", Hunks: []Hunk{{At: Anchor{Line: 2, Hash: HashLine("stale")}, Delete: 1}}},
	}}
	staleStaged, staleErr := Stage(files, badSet)
	if staleErr == nil || staleStaged != nil {
		t.Fatalf("Stage with stale second file = (%v, %v), want nil + error", staleStaged, staleErr)
	}
	var anchorErr *AnchorError
	if !errors.As(staleErr, &anchorErr) || anchorErr.Path != "/w/b.txt" {
		t.Fatalf("error = %v, want b.txt AnchorError", staleErr)
	}

	// Duplicate paths and missing files are rejected.
	if _, err := Stage(files, Set{Files: []FilePatch{set.Files[0], set.Files[0]}}); err == nil {
		t.Fatal("duplicate patched path accepted")
	}
	if _, err := Stage(files, Set{Files: []FilePatch{{Path: "/w/missing.txt", Hunks: set.Files[0].Hunks}}}); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestFormatHashAndAnchorExamples(t *testing.T) {
	if FormatHash(0) != "00" || FormatHash(35) != "0z" || FormatHash(36) != "10" || FormatHash(1295) != "zz" {
		t.Fatalf("base36 formatting wrong: %q %q %q %q", FormatHash(0), FormatHash(35), FormatHash(36), FormatHash(1295))
	}
	if linesOf("a\nb\n")[1] != "b" {
		t.Fatal("test helper broken")
	}
}
