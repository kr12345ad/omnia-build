package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/genai-io/san/internal/infra/proc"
)

type listedPackage struct {
	Dir          string
	ImportPath   string
	GoFiles      []string
	CgoFiles     []string
	TestGoFiles  []string
	XTestGoFiles []string
}

type commandResult struct {
	output    string
	truncated bool
	exitCode  int
	err       error
	timedOut  bool
	duration  time.Duration
}

// Run executes plan for the files changed under dir. changed may be relative
// to dir or absolute. Non-Go files are ignored. All captured output is
// bounded; the returned VerifyResult also carries a compact Summary.
func Run(ctx context.Context, dir string, changed []string, plan VerifyPlan) VerifyResult {
	start := time.Now()
	absDir := dir
	if abs, err := filepath.Abs(dir); err == nil {
		absDir = abs
	}
	absDir = filepath.Clean(absDir)

	res := VerifyResult{
		Format: StepResult{Status: StatusSkipped},
		Build:  StepResult{Status: StatusSkipped},
		Tests:  StepResult{Status: StatusSkipped},
	}

	runCtx, cancel := context.WithTimeout(ctx, plan.EffectiveTimeout())
	defer cancel()

	goFiles := changedGoFiles(absDir, changed)

	// gofmt check with go/format, in-process.
	formatStart := time.Now()
	var formatDiags []Diagnostic
	var formatLines []string
	if len(goFiles) > 0 {
		for _, path := range goFiles {
			src, err := os.ReadFile(path)
			if err != nil {
				formatDiags = append(formatDiags, Diagnostic{
					Path:    displayPath(absDir, path),
					Message: "gofmt: " + err.Error(),
				})
				formatLines = append(formatLines, displayPath(absDir, path)+": "+err.Error())
				continue
			}
			formatted, err := format.Source(src)
			if err != nil {
				formatDiags = append(formatDiags, Diagnostic{
					Path:    displayPath(absDir, path),
					Message: "gofmt: " + err.Error(),
				})
				formatLines = append(formatLines, displayPath(absDir, path)+": "+err.Error())
				continue
			}
			if !bytes.Equal(formatted, src) {
				line := firstDiffLine(string(src), string(formatted))
				diag := Diagnostic{
					Path:    displayPath(absDir, path),
					Line:    line,
					Message: "gofmt: file is not formatted (run gofmt -w)",
				}
				attachContext(&diag, path, line)
				formatDiags = append(formatDiags, diag)
				if line > 0 {
					formatLines = append(formatLines, fmt.Sprintf("%s:%d: not gofmt-formatted", diag.Path, line))
				} else {
					formatLines = append(formatLines, diag.Path+": not gofmt-formatted")
				}
			}
		}
		res.Format = StepResult{Status: StatusPassed, Duration: time.Since(formatStart)}
		if len(formatDiags) > 0 {
			out, truncated := boundOutput(strings.Join(formatLines, "\n"), maxOutputLines, maxOutputBytes)
			res.Format = StepResult{
				Status:    StatusFailed,
				Duration:  time.Since(formatStart),
				Output:    out,
				Truncated: truncated,
			}
			appendDiagnostics(&res, formatDiags)
		}
	}

	if len(goFiles) == 0 {
		res.OK = true
		res.Duration = time.Since(start)
		res.Summary = buildSummary(&res, "no changed Go files")
		return res
	}

	noSteps := !plan.Build && !plan.TestsEnabled()
	if noSteps {
		res.OK = res.Format.Status != StatusFailed
		res.Duration = time.Since(start)
		res.Summary = buildSummary(&res, "no build or test step requested")
		return res
	}

	// Map changed files to packages with `go list -e -json ./...`.
	listStart := time.Now()
	pkgs, listOut, listCode, listTimedOut, listTruncated, listErr := runGoList(runCtx, absDir)
	listDur := time.Since(listStart)
	if listErr != nil {
		status := StatusFailed
		if listTimedOut {
			status = StatusTimedOut
		}
		out, truncated := boundOutput(listOut, maxOutputLines, maxOutputBytes)
		step := StepResult{
			Status:    status,
			Duration:  listDur,
			ExitCode:  listCode,
			Output:    out,
			Truncated: truncated || listTruncated,
		}
		if plan.Build {
			res.Build = step
		}
		if plan.TestsEnabled() {
			if !plan.Build {
				res.Tests = step
			} else {
				res.Tests = StepResult{Status: StatusSkipped}
			}
		}
		res.OK = false
		res.Duration = time.Since(start)
		res.Summary = buildSummary(&res, "go list failed")
		return res
	}

	affected := affectedPackages(absDir, goFiles, changedModuleFiles(absDir, changed), pkgs)
	sort.Strings(affected)
	res.Packages = affected

	if len(affected) == 0 {
		res.OK = res.Format.Status != StatusFailed
		res.Duration = time.Since(start)
		res.Summary = buildSummary(&res, "no affected Go packages")
		return res
	}

	if plan.Build {
		args := append([]string{"build"}, affected...)
		cr := runGoCommand(runCtx, absDir, args...)
		step, diags := stepFromResult(absDir, cr)
		res.Build = step
		appendDiagnostics(&res, diags)
	}

	if plan.TestsEnabled() {
		if res.Build.Status == StatusFailed || res.Build.Status == StatusTimedOut {
			res.Tests = StepResult{Status: StatusSkipped}
		} else {
			args := []string{"test", "-count=1"}
			if pattern := plan.TestPattern(); pattern != "" {
				args = append(args, "-run", pattern)
			}
			args = append(args, affected...)
			cr := runGoCommand(runCtx, absDir, args...)
			step, diags := stepFromResult(absDir, cr)
			res.Tests = step
			appendDiagnostics(&res, diags)
		}
	}

	res.OK = res.Format.Status != StatusFailed &&
		res.Build.Status != StatusFailed && res.Build.Status != StatusTimedOut &&
		res.Tests.Status != StatusFailed && res.Tests.Status != StatusTimedOut
	res.Duration = time.Since(start)
	res.Summary = buildSummary(&res, "")
	return res
}

// changedGoFiles returns sorted existing .go files among changed.
func changedGoFiles(absDir string, changed []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range changed {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(absDir, p)
		}
		p = filepath.Clean(p)
		if filepath.Ext(p) != ".go" {
			continue
		}
		if seen[p] {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// changedModuleFiles returns true when go.mod or go.sum changed, which can
// invalidate every package in the module.
func changedModuleFiles(absDir string, changed []string) bool {
	for _, p := range changed {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(absDir, p)
		}
		base := filepath.Base(filepath.Clean(p))
		if base == "go.mod" || base == "go.sum" {
			return true
		}
	}
	return false
}

func affectedPackages(absDir string, goFiles []string, moduleChanged bool, pkgs []listedPackage) []string {
	fileSet := make(map[string]bool, len(goFiles))
	for _, f := range goFiles {
		fileSet[f] = true
	}
	seen := map[string]bool{}
	var affected []string
	for _, pkg := range pkgs {
		if pkg.ImportPath == "" || pkg.Dir == "" {
			continue
		}
		if seen[pkg.ImportPath] {
			continue
		}
		if moduleChanged {
			seen[pkg.ImportPath] = true
			affected = append(affected, pkg.ImportPath)
			continue
		}
		pkgDir := filepath.Clean(pkg.Dir)
		if !filepath.IsAbs(pkgDir) {
			pkgDir = filepath.Join(absDir, pkgDir)
		}
		hit := false
		for _, list := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.TestGoFiles, pkg.XTestGoFiles} {
			for _, name := range list {
				if fileSet[filepath.Join(pkgDir, name)] {
					hit = true
					break
				}
			}
			if hit {
				break
			}
		}
		if hit {
			seen[pkg.ImportPath] = true
			affected = append(affected, pkg.ImportPath)
		}
	}
	return affected
}

func runGoList(ctx context.Context, dir string) (pkgs []listedPackage, out string, exitCode int, timedOut bool, truncated bool, err error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-json", "./...")
	cmd.Dir = dir
	proc.DetachSession(cmd)
	cmd.Cancel = func() error { return proc.TerminateGroup(cmd, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	stdout, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		return nil, pipeErr.Error(), 0, false, false, pipeErr
	}
	capture := &captureBuffer{}
	cmd.Stderr = capture
	if startErr := cmd.Start(); startErr != nil {
		return nil, startErr.Error(), 0, errors.Is(ctx.Err(), context.DeadlineExceeded), false, startErr
	}

	var decodeErr error
	dec := json.NewDecoder(stdout)
	for {
		var pkg listedPackage
		if derr := dec.Decode(&pkg); derr != nil {
			if !errors.Is(derr, io.EOF) {
				decodeErr = derr
			}
			break
		}
		pkgs = append(pkgs, pkg)
	}
	if decodeErr != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
	} else if decodeErr != nil {
		waitErr = decodeErr
	}
	timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
	out = capture.String()
	if out == "" && waitErr != nil {
		out = waitErr.Error()
	}
	return pkgs, out, exitCode, timedOut, capture.Omitted(), waitErr
}

func runGoCommand(ctx context.Context, dir string, args ...string) commandResult {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	proc.DetachSession(cmd)
	cmd.Cancel = func() error { return proc.TerminateGroup(cmd, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second

	capture := &captureBuffer{}
	cmd.Stdout = capture
	cmd.Stderr = capture
	err := cmd.Run()
	res := commandResult{
		output:    capture.String(),
		truncated: capture.Omitted(),
		err:       err,
		timedOut:  errors.Is(ctx.Err(), context.DeadlineExceeded),
		duration:  time.Since(start),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.exitCode = exitErr.ExitCode()
		}
		if res.output == "" {
			if res.timedOut {
				res.output = "timed out"
			} else {
				res.output = err.Error()
			}
		}
	}
	return res
}

func stepFromResult(dir string, cr commandResult) (StepResult, []Diagnostic) {
	status := StatusPassed
	if cr.timedOut {
		status = StatusTimedOut
	} else if cr.err != nil {
		status = StatusFailed
	}
	out, truncated := boundOutput(cr.output, maxOutputLines, maxOutputBytes)
	step := StepResult{
		Status:    status,
		Duration:  cr.duration,
		ExitCode:  cr.exitCode,
		Output:    out,
		Truncated: truncated || cr.truncated,
	}
	var diags []Diagnostic
	if status == StatusFailed {
		diags = parseDiagnostics(dir, cr.output, maxDiagnostics)
	}
	return step, diags
}

func appendDiagnostics(res *VerifyResult, diags []Diagnostic) {
	for _, d := range diags {
		if len(res.Diagnostics) >= maxDiagnostics {
			return
		}
		duplicate := false
		for _, existing := range res.Diagnostics {
			if existing.Path == d.Path && existing.Line == d.Line && existing.Column == d.Column && existing.Message == d.Message {
				duplicate = true
				break
			}
		}
		if !duplicate {
			res.Diagnostics = append(res.Diagnostics, d)
		}
	}
}

// firstDiffLine returns the 1-based first line where two texts differ, or 0.
func firstDiffLine(a, b string) int {
	al := strings.Split(a, "\n")
	bl := strings.Split(b, "\n")
	for i := 0; i < max(len(al), len(bl)); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			return i + 1
		}
	}
	return 0
}
