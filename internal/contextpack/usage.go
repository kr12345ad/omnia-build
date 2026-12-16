package contextpack

import "fmt"

// Usage is provider-reported token accounting for one request. InputTokens,
// CacheReadTokens, and CacheWriteTokens are disjoint, matching SDK usage:
// total prompt tokens are their sum. Negative values are treated as zero.
type Usage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
}

// Add accumulates another request's usage into u. Incoming values are clamped
// to zero, matching the other Usage accessors.
func (u *Usage) Add(other Usage) {
	if u == nil {
		return
	}
	u.InputTokens += nonNegative(other.InputTokens)
	u.CacheReadTokens += nonNegative(other.CacheReadTokens)
	u.CacheWriteTokens += nonNegative(other.CacheWriteTokens)
}

// TotalInputTokens returns the full prompt size: fresh input plus cache reads
// and cache writes.
func (u Usage) TotalInputTokens() int {
	return nonNegative(u.InputTokens) + nonNegative(u.CacheReadTokens) + nonNegative(u.CacheWriteTokens)
}

// CacheHitRatio returns the fraction of prompt tokens served from cache, in
// [0, 1]. It returns 0 when no prompt tokens were reported.
func (u Usage) CacheHitRatio() float64 {
	total := u.TotalInputTokens()
	if total == 0 {
		return 0
	}
	return float64(nonNegative(u.CacheReadTokens)) / float64(total)
}

// SavedTokens returns the input tokens served from cache instead of fresh
// input.
func (u Usage) SavedTokens() int {
	return nonNegative(u.CacheReadTokens)
}

// Summary returns a compact one-line cache summary for /context cache, e.g.
// "cache hit 98.9% · saved 140.0k · in 141.5k (fresh 500 · read 140.0k · write 1.0k)".
func (u Usage) Summary() string {
	return fmt.Sprintf("cache hit %.1f%% · saved %s · in %s (fresh %s · read %s · write %s)",
		u.CacheHitRatio()*100,
		formatTokens(u.SavedTokens()),
		formatTokens(u.TotalInputTokens()),
		formatTokens(nonNegative(u.InputTokens)),
		formatTokens(nonNegative(u.CacheReadTokens)),
		formatTokens(nonNegative(u.CacheWriteTokens)),
	)
}

func nonNegative(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
