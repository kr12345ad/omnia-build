package verify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/vtest\n\ngo 1.21\n")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return dir
}

func TestParseTestsValue(t *testing.T) {
	good := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{false, ""},
		{true, "true"},
		{"", ""},
		{"false", ""},
		{"TRUE", "true"},
		{"all", "true"},
		{" TestFoo ", "TestFoo"},
		{"^Test(A|B)$", "^Test(A|B)$"},
	}
	for _, tc := range good {
		got, err := ParseTestsValue(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseTestsValue(%#v) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []any{12, "(", []string{"TestFoo"}} {
		if got, err := ParseTestsValue(bad); err == nil {
			t.Errorf("ParseTestsValue(%#v) = %q, want error", bad, got)
		}
	}
	plan := VerifyPlan{Tests: "TestFoo"}
	if !plan.TestsEnabled() || plan.TestPattern() != "TestFoo" {
		t.Fatalf("plan tests = enabled %v pattern %q", plan.TestsEnabled(), plan.TestPattern())
	}
	if (VerifyPlan{}).TestsEnabled() || (VerifyPlan{Tests: "false"}).TestsEnabled() {
		t.Fatal("zero/false plan should disable tests")
	}
	if got := (VerifyPlan{}).EffectiveTimeout(); got != DefaultTimeout {
		t.Fatalf("default timeout = %v", got)
	}
}

func TestVerifyPassBuildAndTests(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": `package main

func add(a, b int) int {
	return a + b
}

func main() {}
`,
		"main_test.go": `package main

import "testing"

func TestAdd(t *testing.T) {
	if add(1, 2) != 3 {
		t.Fatal("bad sum")
	}
}
`,
	})
	res := Run(context.Background(), dir, []string{"main.go", "main_test.go"}, VerifyPlan{
		Build: true,
		Tests: "true",
	})
	if !res.OK {
		t.Fatalf("verify failed: %s", res.Summary)
	}
	if res.Format.Status != StatusPassed || res.Build.Status != StatusPassed || res.Tests.Status != StatusPassed {
		t.Fatalf("statuses = format %s build %s tests %s\n%s", res.Format.Status, res.Build.Status, res.Tests.Status, res.Summary)
	}
	if len(res.Packages) != 1 || res.Packages[0] != "example.com/vtest" {
		t.Fatalf("packages = %v", res.Packages)
	}
	if res.Duration <= 0 || res.Duration > 60*time.Second {
		t.Fatalf("duration = %v", res.Duration)
	}
	if !strings.Contains(res.Summary, "verify passed") || !strings.Contains(res.Summary, "build passed") || !strings.Contains(res.Summary, "tests passed") {
		t.Fatalf("summary = %q", res.Summary)
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", res.Diagnostics)
	}
}

func TestVerifyCompileFailureHasContextAndBoundsOutput(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": `package main

import "fmt"

func helper() {
	fmt.Println("helper")
}

func main() {
	missingCall()
	fmt.Println("after")
}

func trailing() {
	fmt.Println("tail one")
	fmt.Println("tail two")
}
`,
		"main_test.go": `package main

import "testing"

func TestOK(t *testing.T) {}
`,
	})
	res := Run(context.Background(), dir, []string{"main.go"}, VerifyPlan{Build: true, Tests: "true"})
	if res.OK {
		t.Fatalf("compile failure passed: %s", res.Summary)
	}
	if res.Format.Status != StatusPassed {
		t.Fatalf("format status = %s: %s", res.Format.Status, res.Format.Output)
	}
	if res.Build.Status != StatusFailed {
		t.Fatalf("build status = %s: %s", res.Build.Status, res.Build.Output)
	}
	if res.Tests.Status != StatusSkipped {
		t.Fatalf("tests status = %s, want skipped after build failure", res.Tests.Status)
	}
	if len(res.Diagnostics) == 0 {
		t.Fatalf("no diagnostics parsed: build output = %q", res.Build.Output)
	}
	d := res.Diagnostics[0]
	if d.Path != "main.go" || d.Line != 10 || !strings.Contains(d.Message, "undefined: missingCall") {
		t.Fatalf("diagnostic = %+v", d)
	}
	if d.Signature != "func main()" {
		t.Fatalf("signature = %q, want func main()", d.Signature)
	}
	if len(d.Context) != 11 {
		t.Fatalf("context lines = %d, want 11: %+v", len(d.Context), d.Context)
	}
	if d.Context[0].Line != 5 || d.Context[len(d.Context)-1].Line != 15 {
		t.Fatalf("context range = %d..%d, want 5..15", d.Context[0].Line, d.Context[len(d.Context)-1].Line)
	}
	if !strings.Contains(res.Summary, "verify failed") || !strings.Contains(res.Summary, "undefined: missingCall") ||
		!strings.Contains(res.Summary, "in func main()") || !strings.Contains(res.Summary, ">   10 |") {
		t.Fatalf("summary missing diagnostic context:\n%s", res.Summary)
	}
	if lines := strings.Count(res.Summary, "\n") + 1; lines > 30 {
		t.Fatalf("summary too long (%d lines):\n%s", lines, res.Summary)
	}
}

func TestVerifyTestFailureAndPattern(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": `package main

func value() int { return 1 }

func main() {}
`,
		"main_test.go": `package main

import "testing"

func TestPass(t *testing.T) {}

func TestFail(t *testing.T) {
	t.Fatal("intentional failure")
}
`,
	})
	res := Run(context.Background(), dir, []string{"main_test.go"}, VerifyPlan{Build: true, Tests: "true"})
	if res.OK {
		t.Fatalf("failing test passed: %s", res.Summary)
	}
	if res.Build.Status != StatusPassed || res.Tests.Status != StatusFailed {
		t.Fatalf("statuses = build %s tests %s", res.Build.Status, res.Tests.Status)
	}
	if !strings.Contains(res.Summary, "verify failed") || !strings.Contains(res.Tests.Output, "intentional failure") {
		t.Fatalf("summary/output missing failure:\n%s\n---\n%s", res.Summary, res.Tests.Output)
	}
	if !strings.Contains(res.Summary, "intentional failure") {
		t.Fatalf("summary missing bounded test output tail:\n%s", res.Summary)
	}
	if lines := strings.Count(res.Tests.Output, "\n") + 1; lines > maxOutputLines {
		t.Fatalf("test output not bounded: %d lines", lines)
	}

	// String tests value selects a subset with -run; the failing test is excluded.
	res = Run(context.Background(), dir, []string{"main_test.go"}, VerifyPlan{Build: true, Tests: "^TestPass$"})
	if !res.OK || res.Tests.Status != StatusPassed {
		t.Fatalf("pattern run should pass: %s", res.Summary)
	}
}

func TestVerifyTestFileCompileFailure(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": "package main\n\nfunc main() {}\n",
		"main_test.go": `package main

import "testing"

func TestBroken(t *testing.T) {
	var x int = "wrong"
	_ = x
}
`,
	})
	res := Run(context.Background(), dir, []string{"main_test.go"}, VerifyPlan{Tests: "true"})
	if res.OK || res.Tests.Status != StatusFailed {
		t.Fatalf("broken test file should fail tests: %s", res.Summary)
	}
	if res.Build.Status != StatusSkipped {
		t.Fatalf("build status = %s, want skipped", res.Build.Status)
	}
	if len(res.Diagnostics) == 0 || res.Diagnostics[0].Path != "main_test.go" {
		t.Fatalf("diagnostics = %+v, output = %q", res.Diagnostics, res.Tests.Output)
	}
	if res.Diagnostics[0].Signature != "func TestBroken(t *testing.T)" {
		t.Fatalf("signature = %q", res.Diagnostics[0].Signature)
	}
}

func TestVerifyTimeout(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": "package main\n\nfunc main() {}\n",
		"main_test.go": `package main

import (
	"testing"
	"time"
)

func TestSlow(t *testing.T) {
	time.Sleep(10 * time.Second)
}
`,
	})
	start := time.Now()
	res := Run(context.Background(), dir, []string{"main_test.go"}, VerifyPlan{
		Tests:   "true",
		Timeout: 800 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if res.OK || res.Tests.Status != StatusTimedOut {
		t.Fatalf("timeout expected: status %s ok %v elapsed %v\n%s", res.Tests.Status, res.OK, elapsed, res.Summary)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("timeout not enforced promptly: %v", elapsed)
	}
	if !strings.Contains(res.Summary, "timed out") {
		t.Fatalf("summary missing timeout: %s", res.Summary)
	}
}

func TestVerifyGofmtFailure(t *testing.T) {
	dir := newTestModule(t, map[string]string{
		"main.go": "package main\n\nfunc main() {\n}\nfunc helper(){}\n",
	})
	res := Run(context.Background(), dir, []string{"main.go"}, VerifyPlan{Build: true})
	if res.OK {
		t.Fatalf("unformatted file passed: %s", res.Summary)
	}
	if res.Format.Status != StatusFailed {
		t.Fatalf("format status = %s", res.Format.Status)
	}
	if len(res.Diagnostics) == 0 || !strings.Contains(res.Diagnostics[0].Message, "gofmt") {
		t.Fatalf("format diagnostics = %+v", res.Diagnostics)
	}
	if !strings.Contains(res.Summary, "gofmt failed") {
		t.Fatalf("summary = %s", res.Summary)
	}
}

func TestVerifyIgnoresNonGoChanges(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "README.md"), "hello\n")
	res := Run(context.Background(), dir, []string{"README.md"}, VerifyPlan{Build: true, Tests: "true"})
	if !res.OK || res.Build.Status != StatusSkipped || res.Tests.Status != StatusSkipped || res.Format.Status != StatusSkipped {
		t.Fatalf("non-Go verify = %+v", res)
	}
	if !strings.Contains(res.Summary, "verify skipped: no changed Go files") {
		t.Fatalf("summary = %q", res.Summary)
	}
}

func TestVerifyBoundsHugeOutput(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		b.WriteString("a long noisy test line\n")
	}
	out, truncated := boundOutput(b.String(), maxOutputLines, maxOutputBytes)
	if !truncated {
		t.Fatal("huge output not marked truncated")
	}
	if lines := strings.Count(out, "\n") + 1; lines > maxOutputLines+2 {
		t.Fatalf("bounded output has %d lines", lines)
	}
	if len(out) > maxOutputBytes+64 {
		t.Fatalf("bounded output has %d bytes", len(out))
	}
	if !strings.Contains(out, "omitted") {
		t.Fatalf("bounded output missing line-omission marker:\n%s", out[:min(len(out), 300)])
	}
	longBytes, truncated := boundOutput(strings.Repeat("x", maxOutputBytes*3), maxOutputLines, maxOutputBytes)
	if !truncated || len(longBytes) > maxOutputBytes+64 || !strings.Contains(longBytes, "truncated") {
		t.Fatalf("byte cap failed: truncated=%v len=%d", truncated, len(longBytes))
	}
}
