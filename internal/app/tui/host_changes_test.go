package tui

import (
	"strings"
	"testing"

	"github.com/genai-io/san/internal/changes"
)

func TestChangesRowsOnePerHunk(t *testing.T) {
	files := []changes.File{{
		Path:   "a.go",
		Status: changes.Modified,
		Hunks: []changes.Hunk{
			{Header: "@@ -1,2 +1,2 @@", Lines: []string{"-old", "+new"}, Added: 1, Removed: 1},
			{Header: "@@ -9,2 +9,3 @@", Lines: []string{" keep", "+extra"}, Added: 1},
		},
	}}
	rows := changesRows(files)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].Name != "a.go" || rows[1].Name != "a.go · hunk 2" {
		t.Fatalf("names = %q, %q", rows[0].Name, rows[1].Name)
	}
	if rows[0].Meta != "+1 -1" || rows[1].Meta != "+1 -0" {
		t.Fatalf("metas = %q, %q", rows[0].Meta, rows[1].Meta)
	}
	if !strings.Contains(rows[0].DetailBody, "-old") || !strings.Contains(rows[1].DetailBody, "+extra") {
		t.Fatalf("detail bodies = %q / %q", rows[0].DetailBody, rows[1].DetailBody)
	}
	if target, hunk, ok := changeRowTarget(files, rows[1]); !ok || target.Path != "a.go" || hunk.Header != "@@ -9,2 +9,3 @@" {
		t.Fatalf("target = %+v %+v %v", target, hunk, ok)
	}
}

func TestChangesRowsUntrackedAndBinary(t *testing.T) {
	files := []changes.File{
		{Path: "new.txt", Status: changes.Added, Untracked: true, Hunks: []changes.Hunk{{Header: "@@ -0,0 +1,1 @@", Lines: []string{"+hi"}, Added: 1}}},
		{Path: "blob.bin", Status: changes.Modified, Binary: true},
	}
	rows := changesRows(files)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].StateLabel != "new file" || !strings.Contains(rows[1].StateLabel, "binary") {
		t.Fatalf("labels = %q, %q", rows[0].StateLabel, rows[1].StateLabel)
	}
	if _, _, ok := changeRowTarget(files, rows[1]); !ok {
		t.Fatal("binary row should resolve to its file")
	}
}
