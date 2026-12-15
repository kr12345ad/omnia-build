package shellengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestSession(t *testing.T, cfg Config) *Session {
	t.Helper()
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.PromptGrace == 0 {
		cfg.PromptGrace = 100 * time.Millisecond
	}
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	sess, err := NewSession(cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func runOK(t *testing.T, sess *Session, command string) Result {
	t.Helper()
	res, err := sess.Run(context.Background(), command)
	if err != nil {
		t.Fatalf("Run(%q) error: %v (result=%+v)", command, err, res)
	}
	if res.ExitCode != 0 {
		t.Fatalf("Run(%q) exit=%d stderr=%q delta=%q", command, res.ExitCode, res.Stderr, res.Delta)
	}
	return res
}

func TestSessionPersistsCdExportAndFunctions(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sess := newTestSession(t, Config{Dir: dir})

	runOK(t, sess, "cd sub")
	res := runOK(t, sess, "pwd")
	if strings.TrimSpace(res.Stdout) != canonicalDir(sub) {
		t.Fatalf("pwd after cd = %q, want %q", res.Stdout, canonicalDir(sub))
	}
	runOK(t, sess, "export FOO=bar")
	res = runOK(t, sess, "echo $FOO")
	if res.Stdout != "bar\n" {
		t.Fatalf("echo $FOO = %q, want bar", res.Stdout)
	}
	runOK(t, sess, `greet() { echo "fn-$FOO"; }`)
	res = runOK(t, sess, "greet")
	if res.Stdout != "fn-bar\n" {
		t.Fatalf("greet = %q, want fn-bar", res.Stdout)
	}
	runOK(t, sess, "COUNTER=42")
	res = runOK(t, sess, "echo $((COUNTER + 1))")
	if res.Stdout != "43\n" {
		t.Fatalf("arithmetic result = %q, want 43", res.Stdout)
	}
	if sess.Cwd() != canonicalDir(sub) {
		t.Fatalf("Cwd() = %q, want %q", sess.Cwd(), canonicalDir(sub))
	}
}

func TestSessionExplicitBash(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	sess := newTestSession(t, Config{Shell: "bash"})
	dir := t.TempDir()
	runOK(t, sess, "cd "+dir)
	runOK(t, sess, "export BASH_TEST=ok")
	res := runOK(t, sess, "pwd; echo $BASH_TEST")
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if len(lines) != 2 || canonicalDir(lines[0]) != canonicalDir(dir) || lines[1] != "ok" {
		t.Fatalf("bash state result = %q", res.Stdout)
	}
}

func TestSessionStdoutStderrAndNoTrailingNewline(t *testing.T) {
	sess := newTestSession(t, Config{})
	res := runOK(t, sess, "printf 'out line\\n'; printf 'err line\\n' >&2")
	if res.Stdout != "out line\n" {
		t.Fatalf("Stdout = %q", res.Stdout)
	}
	if res.Stderr != "err line\n" {
		t.Fatalf("Stderr = %q", res.Stderr)
	}
	if res.FastPath {
		t.Fatal("shell path marked FastPath")
	}
	res = runOK(t, sess, "printf 'hello'")
	if res.Stdout != "hello" {
		t.Fatalf("Stdout = %q, want exact hello without newline", res.Stdout)
	}
	if res.Summary != "ok: 1 line, 5 bytes" {
		t.Fatalf("Summary = %q", res.Summary)
	}
}

func TestSessionNonZeroExitAndDelta(t *testing.T) {
	sess := newTestSession(t, Config{})
	command := "printf 'context before failure\\n'; printf 'fatal detail\\n' >&2; (exit 7)"
	res, err := sess.Run(context.Background(), command)
	if err != nil {
		t.Fatalf("non-zero exit returned error: %v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", res.ExitCode)
	}
	if res.Stop != StopCompleted {
		t.Fatalf("Stop = %q, want completed", res.Stop)
	}
	if !strings.HasPrefix(res.Summary, "exit 7:") {
		t.Fatalf("Summary = %q", res.Summary)
	}
	if !strings.Contains(res.Delta, "fatal detail") {
		t.Fatalf("Delta missing stderr: %q", res.Delta)
	}
	if !strings.Contains(res.Delta, "context before failure") {
		t.Fatalf("Delta missing stdout context: %q", res.Delta)
	}
	// The shell survives a non-zero exit.
	res = runOK(t, sess, "echo still-alive")
	if res.Stdout != "still-alive\n" {
		t.Fatalf("after non-zero: %q", res.Stdout)
	}
}

func TestSessionSyntaxErrorDoesNotKillShell(t *testing.T) {
	sess := newTestSession(t, Config{})
	res, err := sess.Run(context.Background(), "if then")
	if err != nil {
		t.Fatalf("syntax error Run error: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("syntax error exit = 0, result=%+v", res)
	}
	res = runOK(t, sess, "echo alive-after-syntax-error")
	if res.Stdout != "alive-after-syntax-error\n" {
		t.Fatalf("after syntax error: %q", res.Stdout)
	}
}

func TestSessionTimeoutKillsProcessTreeAndRecovers(t *testing.T) {
	dir := t.TempDir()
	sess := newTestSession(t, Config{Dir: dir, Timeout: 5 * time.Second})
	marker := filepath.Join(dir, "should-not-exist")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := sess.Run(ctx, "(sleep 0.8; touch should-not-exist) & wait")
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want DeadlineExceeded", err)
	}
	if res.Stop != StopTimeout || !res.TimedOut {
		t.Fatalf("result stop=%q timedOut=%v", res.Stop, res.TimedOut)
	}
	if res.ExitCode != 124 {
		t.Fatalf("ExitCode = %d, want 124", res.ExitCode)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	// Wait past the point the background child would have created the marker.
	time.Sleep(800 * time.Millisecond)
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("background child survived timeout; process group was not killed")
	}
	// The session restarts transparently and still starts in the tracked cwd.
	res, err = sess.Run(context.Background(), "pwd")
	if err != nil {
		t.Fatalf("Run after timeout: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != canonicalDir(dir) {
		t.Fatalf("pwd after timeout = %q, want %q", res.Stdout, canonicalDir(dir))
	}
}

func TestSessionDefaultTimeoutConfig(t *testing.T) {
	sess := newTestSession(t, Config{Timeout: 180 * time.Millisecond})
	start := time.Now()
	res, err := sess.Run(context.Background(), "sleep 5")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want DeadlineExceeded", err)
	}
	if res.Stop != StopTimeout || !res.TimedOut {
		t.Fatalf("result = %+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("default timeout took too long: %v", time.Since(start))
	}
}

func TestSessionIdleWatchdog(t *testing.T) {
	sess := newTestSession(t, Config{IdleTimeout: 150 * time.Millisecond, PromptGrace: -1})
	start := time.Now()
	res, err := sess.Run(context.Background(), "sleep 5")
	if !errors.Is(err, ErrIdleTimeout) {
		t.Fatalf("error = %v, want ErrIdleTimeout", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("idle error should match DeadlineExceeded too: %v", err)
	}
	if res.Stop != StopIdle || !res.TimedOut {
		t.Fatalf("result stop=%q timedOut=%v", res.Stop, res.TimedOut)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("idle kill took too long: %v", time.Since(start))
	}
	res, err = sess.Run(context.Background(), "echo recovered")
	if err != nil || res.Stdout != "recovered\n" {
		t.Fatalf("Run after idle kill = (%q, %v)", res.Stdout, err)
	}
}

func TestSessionIdleResetByOutput(t *testing.T) {
	sess := newTestSession(t, Config{IdleTimeout: 250 * time.Millisecond, PromptGrace: -1})
	res, err := sess.Run(context.Background(), `i=1; while [ $i -le 4 ]; do echo "tick $i"; sleep 0.1; i=$((i+1)); done`)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d stderr=%q", res.ExitCode, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "tick 1") || !strings.Contains(res.Stdout, "tick 4") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}

func TestSessionPromptDetection(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    string
	}{
		{"yes/no prompt", "printf 'Continue? [y/N] '; sleep 5", "[y/N]"},
		{"password prompt", "printf 'Password: '; sleep 5", "Password:"},
		{"stderr passphrase", "printf 'Enter passphrase: ' >&2; sleep 5", "passphrase"},
		{"overwrite prompt", "printf 'Overwrite file? (y/n) '; sleep 5", "Overwrite"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := newTestSession(t, Config{PromptGrace: 80 * time.Millisecond})
			start := time.Now()
			res, err := sess.Run(context.Background(), tc.command)
			if !errors.Is(err, ErrPromptDetected) {
				t.Fatalf("error = %v, want ErrPromptDetected (result=%+v)", err, res)
			}
			if res.Stop != StopPrompt {
				t.Fatalf("Stop = %q, want prompt", res.Stop)
			}
			if res.Prompt == "" || !strings.Contains(res.Prompt, tc.want) {
				t.Fatalf("Prompt = %q, want contains %q", res.Prompt, tc.want)
			}
			if res.TimedOut || res.Aborted {
				t.Fatalf("unexpected flags: %+v", res)
			}
			if time.Since(start) > 2*time.Second {
				t.Fatalf("prompt kill took too long: %v", time.Since(start))
			}
			if !strings.Contains(res.Delta, res.Prompt) {
				t.Fatalf("Delta missing prompt: %q", res.Delta)
			}
			// Session recovers after prompt kill.
			next := runOK(t, sess, "echo prompt-recovered")
			if next.Stdout != "prompt-recovered\n" {
				t.Fatalf("after prompt kill: %q", next.Stdout)
			}
		})
	}
}

func TestSessionPromptTextThatFinishesIsNotKilled(t *testing.T) {
	sess := newTestSession(t, Config{PromptGrace: 150 * time.Millisecond})
	res, err := sess.Run(context.Background(), "printf 'Overwrite? [y/N] '; sleep 0.03; echo yes")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.Stop != StopCompleted {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Stdout, "yes") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	res = runOK(t, sess, "printf '[y/N]\\n'")
	if res.Stop != StopCompleted {
		t.Fatalf("completed prompt-looking line was flagged: %+v", res)
	}
}

func TestSessionEarlyAbortStream(t *testing.T) {
	sess := newTestSession(t, Config{PromptGrace: -1})
	stream, err := PatternStream("FATAL:")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := sess.RunWithStream(context.Background(), `echo booting; echo "FATAL: disk on fire"; sleep 5`, stream)
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("error = %v, want ErrAborted (result=%+v)", err, res)
	}
	if res.Stop != StopAborted || !res.Aborted {
		t.Fatalf("Stop=%q Aborted=%v", res.Stop, res.Aborted)
	}
	if res.AbortReason != "FATAL:" {
		t.Fatalf("AbortReason = %q, want FATAL:", res.AbortReason)
	}
	if !strings.Contains(res.Stdout, "FATAL: disk on fire") {
		t.Fatalf("stdout missing fatal line: %q", res.Stdout)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("early abort took too long: %v", time.Since(start))
	}
	next := runOK(t, sess, "echo abort-recovered")
	if next.Stdout != "abort-recovered\n" {
		t.Fatalf("after abort: %q", next.Stdout)
	}
}

func TestSessionStreamWindowAndCustomMatcher(t *testing.T) {
	sess := newTestSession(t, Config{PromptGrace: -1})
	calls := 0
	// Window 1 means only the first output chunk is observed; "two" arrives in
	// a later chunk so the command is not aborted.
	stream := &Stream{Window: 1, Match: func(chunk string) string {
		calls++
		if strings.Contains(chunk, "two") {
			return "saw two"
		}
		return ""
	}}
	res, err := sess.RunWithStream(context.Background(), "printf 'one\\n'; sleep 0.15; printf 'two\\n'", stream)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || calls != 1 {
		t.Fatalf("exit=%d calls=%d, want 0 and 1", res.ExitCode, calls)
	}

	calls = 0
	stream = &Stream{Window: 4, Match: func(chunk string) string {
		calls++
		if strings.Contains(chunk, "two") {
			return "saw two"
		}
		return ""
	}}
	res, err = sess.RunWithStream(context.Background(), "printf 'one\\n'; sleep 0.15; printf 'two\\n'; sleep 5", stream)
	if !errors.Is(err, ErrAborted) || res.AbortReason != "saw two" {
		t.Fatalf("Run = (%+v, %v), want abort 'saw two'", res, err)
	}
}

func TestSessionCloseAndRunAfterClose(t *testing.T) {
	sess := newTestSession(t, Config{})
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	res, err := sess.Run(context.Background(), "echo hi")
	if !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("Run after Close error = %v, want ErrSessionClosed", err)
	}
	if res.Command != "echo hi" || res.Stop != StopCanceled {
		t.Fatalf("result = %+v", res)
	}
}

func TestSessionCloseInterruptsRunningCommand(t *testing.T) {
	sess := newTestSession(t, Config{PromptGrace: -1})
	done := make(chan error, 1)
	go func() {
		_, err := sess.Run(context.Background(), "sleep 5")
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	_ = sess.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSessionClosed) {
			t.Fatalf("Run error = %v, want ErrSessionClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after Close")
	}
}

func TestSessionExitCommandEndsShellAndRestarts(t *testing.T) {
	sess := newTestSession(t, Config{})
	res, err := sess.Run(context.Background(), "echo bye; exit 3")
	if err != nil {
		t.Fatalf("exit command error: %v (result=%+v)", err, res)
	}
	if res.ExitCode != 3 {
		t.Fatalf("ExitCode = %d, want 3", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "bye") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	res = runOK(t, sess, "echo restarted")
	if res.Stdout != "restarted\n" {
		t.Fatalf("after exit: %q", res.Stdout)
	}
}

func TestSessionConcurrentRunsSerialize(t *testing.T) {
	sess := newTestSession(t, Config{})
	type outcome struct {
		res Result
		err error
	}
	first := make(chan outcome, 1)
	go func() {
		res, err := sess.Run(context.Background(), "sleep 0.15; echo first")
		first <- outcome{res, err}
	}()
	time.Sleep(30 * time.Millisecond)
	second, err := sess.Run(context.Background(), "echo second")
	if err != nil || second.Stdout != "second\n" {
		t.Fatalf("second Run = (%q, %v)", second.Stdout, err)
	}
	got := <-first
	if got.err != nil || !strings.Contains(got.res.Stdout, "first") {
		t.Fatalf("first Run = (%+v, %v)", got.res, got.err)
	}
}
