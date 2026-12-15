// Package verify runs Go-first verification after file edits: gofmt checks via
// go/format, changed-file-to-package mapping via `go list -json`, then `go
// build` and targeted `go test` for the affected packages. All captured output
// is bounded and compiler errors carry nearby source context.
package verify

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// DefaultTimeout bounds a verification run that does not set its own deadline.
const DefaultTimeout = 120 * time.Second

// VerifyPlan configures which verification steps run and their time budget.
// Tests is a bool/string value: "" / "false" disables tests, "true" / "all"
// runs all tests in affected packages, and any other string is a test regex
// passed to `go test -run`.
type VerifyPlan struct {
	Build   bool          `json:"build"`
	Tests   string        `json:"tests,omitempty"`
	Timeout time.Duration `json:"timeout,omitempty"`
}

// StepStatus is the outcome of one verification step.
type StepStatus string

const (
	StatusSkipped  StepStatus = "skipped"
	StatusPassed   StepStatus = "passed"
	StatusFailed   StepStatus = "failed"
	StatusTimedOut StepStatus = "timed_out"
)

// StepResult is the bounded outcome of one verification step.
type StepResult struct {
	Status    StepStatus    `json:"status"`
	Duration  time.Duration `json:"duration"`
	ExitCode  int           `json:"exitCode,omitempty"`
	Output    string        `json:"output,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
}

// ContextLine is one source line attached to a diagnostic.
type ContextLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Diagnostic is a compiler/gofmt error with optional source context and the
// nearest enclosing function or type signature.
type Diagnostic struct {
	Path      string        `json:"path"`
	Line      int           `json:"line,omitempty"`
	Column    int           `json:"column,omitempty"`
	Message   string        `json:"message"`
	Signature string        `json:"signature,omitempty"`
	Context   []ContextLine `json:"context,omitempty"`
}

// VerifyResult is the complete outcome of a VerifyPlan. The shape is stable
// and bounded so callers can cache or display it without raw logs.
type VerifyResult struct {
	OK          bool          `json:"ok"`
	Format      StepResult    `json:"format"`
	Build       StepResult    `json:"build"`
	Tests       StepResult    `json:"tests"`
	Packages    []string      `json:"packages,omitempty"`
	Diagnostics []Diagnostic  `json:"diagnostics,omitempty"`
	Duration    time.Duration `json:"duration"`
	Summary     string        `json:"summary"`
}

// EffectiveTimeout returns the plan's timeout, or DefaultTimeout when unset.
func (p VerifyPlan) EffectiveTimeout() time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return DefaultTimeout
}

// TestsEnabled reports whether the plan runs go test.
func (p VerifyPlan) TestsEnabled() bool {
	t := strings.TrimSpace(p.Tests)
	if t == "" {
		return false
	}
	switch strings.ToLower(t) {
	case "false", "off", "no", "none", "0":
		return false
	}
	return true
}

// TestPattern returns the -run regexp for tests, or "" when all tests in the
// affected packages should run. Callers must check TestsEnabled first.
func (p VerifyPlan) TestPattern() string {
	if !p.TestsEnabled() {
		return ""
	}
	t := strings.TrimSpace(p.Tests)
	switch strings.ToLower(t) {
	case "true", "all", "yes", "on", "1":
		return ""
	}
	return t
}

// ParseTestsValue normalizes a JSON-style tests option: bool, string, or nil.
// It returns "" when tests are disabled, "true" when all tests should run, or
// a validated test regexp.
func ParseTestsValue(v any) (string, error) {
	switch value := v.(type) {
	case nil:
		return "", nil
	case bool:
		if value {
			return "true", nil
		}
		return "", nil
	case string:
		trimmed := strings.TrimSpace(value)
		switch strings.ToLower(trimmed) {
		case "", "false", "off", "no", "none", "0":
			return "", nil
		case "true", "all", "yes", "on", "1":
			return "true", nil
		}
		if _, err := regexp.Compile(trimmed); err != nil {
			return "", fmt.Errorf("tests must be a boolean or valid go test -run regexp: %v", err)
		}
		return trimmed, nil
	default:
		return "", fmt.Errorf("tests must be a boolean or a test name pattern string")
	}
}
