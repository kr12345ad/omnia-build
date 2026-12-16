package contextpack

import (
	"math"
	"testing"
)

func TestUsageMathAndSummary(t *testing.T) {
	tests := []struct {
		name        string
		usage       Usage
		wantTotal   int
		wantRatio   float64
		wantSaved   int
		wantSummary string
	}{
		{
			name:        "zero",
			usage:       Usage{},
			wantTotal:   0,
			wantRatio:   0,
			wantSaved:   0,
			wantSummary: "cache hit 0.0% · saved 0 · in 0 (fresh 0 · read 0 · write 0)",
		},
		{
			name:        "fresh only",
			usage:       Usage{InputTokens: 1000},
			wantTotal:   1000,
			wantRatio:   0,
			wantSaved:   0,
			wantSummary: "cache hit 0.0% · saved 0 · in 1.0k (fresh 1.0k · read 0 · write 0)",
		},
		{
			name:        "mixed prefix cache",
			usage:       Usage{InputTokens: 500, CacheReadTokens: 140000, CacheWriteTokens: 1000},
			wantTotal:   141500,
			wantRatio:   140000.0 / 141500.0,
			wantSaved:   140000,
			wantSummary: "cache hit 98.9% · saved 140.0k · in 141.5k (fresh 500 · read 140.0k · write 1.0k)",
		},
		{
			name:        "fully cached",
			usage:       Usage{CacheReadTokens: 5000},
			wantTotal:   5000,
			wantRatio:   1,
			wantSaved:   5000,
			wantSummary: "cache hit 100.0% · saved 5.0k · in 5.0k (fresh 0 · read 5.0k · write 0)",
		},
		{
			name:        "cache write only",
			usage:       Usage{CacheWriteTokens: 2000},
			wantTotal:   2000,
			wantRatio:   0,
			wantSaved:   0,
			wantSummary: "cache hit 0.0% · saved 0 · in 2.0k (fresh 0 · read 0 · write 2.0k)",
		},
		{
			name:        "negative values are zero",
			usage:       Usage{InputTokens: -10, CacheReadTokens: 100, CacheWriteTokens: -5},
			wantTotal:   100,
			wantRatio:   1,
			wantSaved:   100,
			wantSummary: "cache hit 100.0% · saved 100 · in 100 (fresh 0 · read 100 · write 0)",
		},
		{
			name:        "millions",
			usage:       Usage{InputTokens: 1000000, CacheReadTokens: 500000},
			wantTotal:   1500000,
			wantRatio:   500000.0 / 1500000.0,
			wantSaved:   500000,
			wantSummary: "cache hit 33.3% · saved 500.0k · in 1.5M (fresh 1.0M · read 500.0k · write 0)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.usage.TotalInputTokens(); got != tt.wantTotal {
				t.Fatalf("TotalInputTokens() = %d, want %d", got, tt.wantTotal)
			}
			gotRatio := tt.usage.CacheHitRatio()
			if math.Abs(gotRatio-tt.wantRatio) > 1e-12 {
				t.Fatalf("CacheHitRatio() = %.12f, want %.12f", gotRatio, tt.wantRatio)
			}
			if gotRatio < 0 || gotRatio > 1 {
				t.Fatalf("CacheHitRatio() = %f, outside [0, 1]", gotRatio)
			}
			if got := tt.usage.SavedTokens(); got != tt.wantSaved {
				t.Fatalf("SavedTokens() = %d, want %d", got, tt.wantSaved)
			}
			summary := tt.usage.Summary()
			if summary != tt.wantSummary {
				t.Fatalf("Summary() = %q, want %q", summary, tt.wantSummary)
			}
			if again := tt.usage.Summary(); again != summary {
				t.Fatalf("Summary() is not deterministic: %q vs %q", again, summary)
			}
		})
	}
}

func TestUsageAddAccumulatesRequests(t *testing.T) {
	var total Usage
	total.Add(Usage{InputTokens: 100, CacheReadTokens: 900, CacheWriteTokens: 50})
	total.Add(Usage{InputTokens: 20, CacheReadTokens: 1980, CacheWriteTokens: -5})
	if total.InputTokens != 120 || total.CacheReadTokens != 2880 || total.CacheWriteTokens != 50 {
		t.Fatalf("accumulated usage = %+v", total)
	}
	if total.TotalInputTokens() != 3050 || total.SavedTokens() != 2880 {
		t.Fatalf("accumulated totals = %d/%d", total.TotalInputTokens(), total.SavedTokens())
	}
	var nilUsage *Usage
	nilUsage.Add(Usage{InputTokens: 1})
}

func TestUsageRatioMatchesParts(t *testing.T) {
	u := Usage{InputTokens: 1200, CacheReadTokens: 3000, CacheWriteTokens: 800}
	total := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	if got := u.TotalInputTokens(); got != total {
		t.Fatalf("TotalInputTokens() = %d, want %d", got, total)
	}
	want := float64(u.CacheReadTokens) / float64(total)
	if got := u.CacheHitRatio(); math.Abs(got-want) > 1e-12 {
		t.Fatalf("CacheHitRatio() = %f, want %f", got, want)
	}
	if got := u.SavedTokens(); got != u.CacheReadTokens {
		t.Fatalf("SavedTokens() = %d, want %d", got, u.CacheReadTokens)
	}
}
