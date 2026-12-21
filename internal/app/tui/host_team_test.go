package tui

import "testing"

func TestNextTeamNameSkipsTaken(t *testing.T) {
	taken := map[string]bool{"team-1": true, "team-3": true}
	if got := nextTeamName(taken); got != "team-2" {
		t.Fatalf("nextTeamName = %q, want team-2", got)
	}
	taken["team-2"] = true
	if got := nextTeamName(taken); got != "team-4" {
		t.Fatalf("nextTeamName = %q, want team-4", got)
	}
}

func TestFirstRowLine(t *testing.T) {
	if got := firstRowLine(" a.txt | 2 +-\n b.txt | 1 +\n"); got != "a.txt | 2 +-" {
		t.Fatalf("firstRowLine = %q", got)
	}
	if got := firstRowLine("  "); got != "" {
		t.Fatalf("firstRowLine empty = %q", got)
	}
}
