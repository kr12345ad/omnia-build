package verify

import (
	"fmt"
	"strings"
	"time"
)

func stepLabel(step StepResult) string {
	if step.Status == "" {
		return string(StatusSkipped)
	}
	switch step.Status {
	case StatusSkipped:
		return "skipped"
	case StatusTimedOut:
		return fmt.Sprintf("timed out (%s)", roundDuration(step.Duration))
	case StatusPassed, StatusFailed:
		return fmt.Sprintf("%s (%s)", step.Status, roundDuration(step.Duration))
	default:
		return string(step.Status)
	}
}

func roundDuration(d time.Duration) string {
	if d >= time.Second {
		return d.Round(10 * time.Millisecond).String()
	}
	if d >= time.Millisecond {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Microsecond).String()
}

// buildSummary renders a compact model-facing summary: one header line with
// step statuses, then a few diagnostics (with source context) or a bounded
// tail of failing test output.
func buildSummary(res *VerifyResult, note string) string {
	var b strings.Builder
	allSkipped := res.Format.Status == StatusSkipped && res.Build.Status == StatusSkipped && res.Tests.Status == StatusSkipped
	if res.OK && allSkipped && note != "" {
		b.WriteString("verify skipped: " + note)
		return b.String()
	}
	verdict := "verify passed"
	if !res.OK {
		verdict = "verify failed"
	}
	header := fmt.Sprintf("%s in %s: gofmt %s, build %s, tests %s",
		verdict, roundDuration(res.Duration),
		stepLabel(res.Format), stepLabel(res.Build), stepLabel(res.Tests))
	if note != "" {
		header += "; " + note
	}
	b.WriteString(header)
	if len(res.Packages) > 0 {
		fmt.Fprintf(&b, "; packages: %s", strings.Join(res.Packages, ", "))
	}

	if !res.OK {
		if len(res.Diagnostics) > 0 {
			for i, d := range res.Diagnostics {
				if i >= maxSummaryDiagnostics {
					fmt.Fprintf(&b, "\n... (%d more diagnostics; see structured details)", len(res.Diagnostics)-maxSummaryDiagnostics)
					break
				}
				b.WriteString("\n")
				b.WriteString(formatDiagnostic(d, true))
			}
		}
		if res.Build.Status == StatusFailed && len(res.Diagnostics) == 0 && res.Build.Output != "" {
			b.WriteString("\nbuild output:\n")
			b.WriteString(indent(headLines(res.Build.Output, maxSummaryTestLines), "  "))
		}
		if res.Tests.Status == StatusFailed && res.Tests.Output != "" && len(res.Diagnostics) == 0 {
			b.WriteString("\ntest output (tail):\n")
			b.WriteString(indent(tailLines(res.Tests.Output, maxSummaryTestLines), "  "))
		}
		if res.Build.Status == StatusTimedOut || res.Tests.Status == StatusTimedOut || res.Format.Status == StatusTimedOut {
			fmt.Fprintf(&b, "\ntimeout: verification exceeded its %s budget", roundDuration(res.Duration))
		}
	}
	return b.String()
}

func indent(s, prefix string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}
