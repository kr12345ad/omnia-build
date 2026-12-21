package shellengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/genai-io/san/internal/infra/proc"
	"github.com/genai-io/san/internal/sandbox"
)

// wrapSandboxArgv is the OS sandbox wrapper. It is a variable so tests can
// substitute a stub without depending on the host's sandbox backend.
var wrapSandboxArgv = sandbox.Wrap

type shellKind int

const (
	shellPOSIX shellKind = iota
	shellPowerShell
)

type shellSpec struct {
	path string
	args []string
	kind shellKind
}

func resolveShellSpec(requested string) (shellSpec, error) {
	if requested == "" {
		shell, err := proc.DefaultShell()
		if err == nil && shell.Path != "" {
			return specForPath(shell.Path), nil
		}
		if bash, ok := proc.BashPath(); ok {
			return specForPath(bash), nil
		}
		return shellSpec{}, fmt.Errorf("shellengine: no shell available: %w", err)
	}
	path, err := exec.LookPath(requested)
	if err != nil {
		if filepath.IsAbs(requested) {
			if info, statErr := os.Stat(requested); statErr == nil && !info.IsDir() {
				path = requested
			} else {
				return shellSpec{}, fmt.Errorf("shellengine: shell %q: %w", requested, err)
			}
		} else {
			return shellSpec{}, fmt.Errorf("shellengine: shell %q: %w", requested, err)
		}
	}
	return specForPath(path), nil
}

func specForPath(path string) shellSpec {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(path), ".exe"))
	switch {
	case base == "pwsh" || strings.Contains(base, "powershell"):
		return shellSpec{
			path: path,
			args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", "-"},
			kind: shellPowerShell,
		}
	case base == "bash":
		return shellSpec{path: path, args: []string{"--noprofile", "--norc"}, kind: shellPOSIX}
	case base == "zsh":
		return shellSpec{path: path, args: []string{"-f"}, kind: shellPOSIX}
	default:
		return shellSpec{path: path, kind: shellPOSIX}
	}
}

// Session is one warm persistent shell. Commands run serially on a Session and
// preserve state (cd, export, functions, shell options) between calls unless a
// watchdog or timeout kills the shell, after which the next Run starts a fresh
// shell in the last tracked working directory.
type Session struct {
	cfg       Config
	spec      shellSpec
	runSem    chan struct{}
	closed    chan struct{}
	closeOnce sync.Once

	// busy is owned by a Pool and guarded by the Pool's mutex.
	busy bool

	mu         sync.Mutex
	proc       *sessionProc
	cwd        string
	cwdTrusted bool
}

// NewSession starts a new persistent shell session. An optional Config may be
// supplied; otherwise defaults are used.
func NewSession(configs ...Config) (*Session, error) {
	cfg := firstConfig(configs)
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	spec, err := resolveShellSpec(normalized.Shell)
	if err != nil {
		return nil, err
	}
	return newSessionWithSpec(normalized, spec, normalized.Dir)
}

func newSessionWithSpec(cfg Config, spec shellSpec, dir string) (*Session, error) {
	s := &Session{
		cfg:        cfg,
		spec:       spec,
		runSem:     make(chan struct{}, 1),
		closed:     make(chan struct{}),
		cwd:        dir,
		cwdTrusted: true,
	}
	if _, err := s.ensureProc(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Cwd returns the session's last tracked working directory.
func (s *Session) Cwd() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

func (s *Session) cwdState() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd, s.cwdTrusted
}

// Alive reports whether the session currently has a running shell process.
func (s *Session) Alive() bool {
	s.mu.Lock()
	sp := s.proc
	s.mu.Unlock()
	if sp == nil {
		return false
	}
	select {
	case <-sp.exited:
		return false
	default:
		return true
	}
}

// Close terminates the session's shell process group. It is idempotent and
// safe to call concurrently with Run, which then returns ErrSessionClosed.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.mu.Lock()
		sp := s.proc
		s.proc = nil
		s.mu.Unlock()
		if sp != nil {
			sp.kill()
		}
	})
	return nil
}

func (s *Session) ensureProc() (*sessionProc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.closed:
		return nil, ErrSessionClosed
	default:
	}
	if s.proc != nil {
		select {
		case <-s.proc.exited:
			old := s.proc
			s.proc = nil
			old.kill()
		default:
			return s.proc, nil
		}
	}
	sp, err := startSessionProc(s.spec, s.cwd, s.cfg.Env, s.cfg.Sandbox, s.cfg.Workspace)
	if err != nil {
		return nil, err
	}
	s.proc = sp
	return sp, nil
}

func (s *Session) dropProc(sp *sessionProc) {
	s.mu.Lock()
	if s.proc == sp {
		s.proc = nil
	}
	s.mu.Unlock()
}

// Run executes command in the persistent shell and returns a compacted,
// exit-code-aware Result. A completed command (including a non-zero exit) has
// err == nil and Stop == StopCompleted. Timeouts, idle kills, prompt kills,
// early aborts, cancellation, and closed sessions return a populated Result
// plus an error matching ErrIdleTimeout, ErrPromptDetected, ErrAborted,
// ErrSessionClosed, or the context error.
func (s *Session) Run(ctx context.Context, command string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()

	select {
	case s.runSem <- struct{}{}:
		defer func() { <-s.runSem }()
	case <-ctx.Done():
		res := canceledResult(command, ctx.Err(), s.cfg.MaxOutputBytes, time.Since(start))
		return res, ctx.Err()
	case <-s.closed:
		return canceledResult(command, ErrSessionClosed, s.cfg.MaxOutputBytes, time.Since(start)), ErrSessionClosed
	}

	select {
	case <-s.closed:
		return canceledResult(command, ErrSessionClosed, s.cfg.MaxOutputBytes, time.Since(start)), ErrSessionClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		return canceledResult(command, err, s.cfg.MaxOutputBytes, time.Since(start)), err
	}

	sp, err := s.ensureProc()
	if err != nil {
		return Result{Command: command}, err
	}

	markerOut, markerErr, err := newMarkers()
	if err != nil {
		return Result{Command: command}, err
	}
	script := buildScript(s.spec.kind, command, markerOut, markerErr)
	if _, err := sp.stdin.WriteString(script); err != nil {
		sp.kill()
		s.dropProc(sp)
		select {
		case <-s.closed:
			return canceledResult(command, ErrSessionClosed, s.cfg.MaxOutputBytes, time.Since(start)), ErrSessionClosed
		default:
		}
		return Result{Command: command}, fmt.Errorf("%w: %w", ErrSessionExited, err)
	}

	runCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && s.cfg.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, s.cfg.Timeout)
		defer cancel()
	}

	watchdog := NewWatchdog(WatchdogConfig{IdleTimeout: s.cfg.IdleTimeout, PromptGrace: s.cfg.PromptGrace})
	limit := rawCaptureLimit(s.cfg.MaxOutputBytes)
	stdoutCap := newCaptureBuffer(limit)
	stderrCap := newCaptureBuffer(limit)
	stdoutScan := newMarkerScanner(markerOut)
	stderrScan := newMarkerScanner(markerErr)
	stream := streamFromContext(ctx)
	streamChunks := 0
	var streamCarry string

	idleTimeout := watchdog.IdleTimeout()
	var idleTimer *time.Timer
	var idleC <-chan time.Time
	if idleTimeout > 0 {
		idleTimer = time.NewTimer(idleTimeout)
		idleC = idleTimer.C
		defer idleTimer.Stop()
	}
	resetIdle := func() {
		if idleTimer == nil {
			return
		}
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(idleTimeout)
	}

	promptGrace := watchdog.PromptGrace()
	var promptTimer *time.Timer
	var promptC <-chan time.Time
	var promptCandidate string
	stopPromptTimer := func() {
		if promptTimer != nil {
			if !promptTimer.Stop() {
				select {
				case <-promptTimer.C:
				default:
				}
			}
		}
		promptTimer = nil
		promptC = nil
	}
	defer stopPromptTimer()

	var watchTail string
	observeChunk := func(chunk []byte) string {
		if len(chunk) == 0 {
			return ""
		}
		resetIdle()
		clean := Sanitize(string(chunk))
		if clean != "" {
			watchTail = updateWatchTail(watchTail, clean)
			if promptGrace > 0 {
				if p := watchdog.DetectPrompt(watchTail); p != "" {
					if p != promptCandidate {
						promptCandidate = p
						if promptTimer == nil {
							promptTimer = time.NewTimer(promptGrace)
						} else {
							if !promptTimer.Stop() {
								select {
								case <-promptTimer.C:
								default:
								}
							}
							promptTimer.Reset(promptGrace)
						}
						promptC = promptTimer.C
					}
				} else {
					promptCandidate = ""
					stopPromptTimer()
				}
			}
		}
		if stream != nil && stream.Match != nil {
			window := stream.Window
			if window <= 0 {
				window = DefaultStreamChunks
			}
			if streamChunks < window {
				streamChunks++
				matchedText := clean
				if streamCarry != "" {
					matchedText = streamCarry + clean
				}
				if reason := stream.Match(matchedText); reason != "" {
					return reason
				}
				streamCarry = tailBytesString(streamCarry+clean, 256)
			}
		}
		return ""
	}

	stdoutDone, stderrDone := false, false
	stdoutEOF, stderrEOF := false, false
	exitCode := 0
	markerCwd := ""
	var stop StopReason
	var promptHit, abortReason string
	closedBySession := false

	exitedCh := sp.exited
	var drainTimer *time.Timer
	var drainC <-chan time.Time
	defer func() {
		if drainTimer != nil {
			drainTimer.Stop()
		}
	}()

loop:
	for {
		if (stdoutDone || stdoutEOF) && (stderrDone || stderrEOF) {
			break
		}
		select {
		case <-s.closed:
			stop = StopCanceled
			closedBySession = true
			break loop
		case <-runCtx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				stop = StopCanceled
			} else {
				stop = StopTimeout
			}
			break loop
		case <-idleC:
			stop = StopIdle
			break loop
		case <-promptC:
			if promptCandidate != "" {
				promptHit = promptCandidate
				stop = StopPrompt
				break loop
			}
		case <-exitedCh:
			exitedCh = nil
			if !stdoutDone && !stderrDone {
				drainTimer = time.NewTimer(200 * time.Millisecond)
				drainC = drainTimer.C
			}
		case <-drainC:
			break loop
		case ev := <-sp.events:
			if ev.eof {
				if ev.kind == streamStdout {
					stdoutEOF = true
				} else {
					stderrEOF = true
				}
				continue
			}
			scan, capBuf := stderrScan, stderrCap
			if ev.kind == streamStdout {
				scan, capBuf = stdoutScan, stdoutCap
			}
			out, done := scan.feed(ev.data)
			if len(out) > 0 {
				_, _ = capBuf.Write(out)
				if reason := observeChunk(out); reason != "" {
					abortReason = reason
					stop = StopAborted
					break loop
				}
			}
			if done {
				if ev.kind == streamStdout {
					stdoutDone = true
				} else {
					stderrDone = true
				}
				if scan.cwd != "" && (markerCwd == "" || ev.kind == streamStdout) {
					markerCwd = scan.cwd
				}
				exitCode = scan.rc
			}
		}
	}

	select {
	case <-s.closed:
		if stop == StopCompleted {
			stop = StopCanceled
			closedBySession = true
		}
	default:
	}

	duration := time.Since(start)
	raw := rawResult{
		command:      command,
		stdoutRaw:    stdoutCap.String(),
		stderrRaw:    stderrCap.String(),
		rawTruncated: stdoutCap.Truncated() || stderrCap.Truncated(),
		duration:     duration,
	}

	if stop != StopCompleted {
		sp.kill()
		s.dropProc(sp)
		raw.stop = stop
		raw.prompt = promptHit
		raw.abortReason = abortReason
		switch stop {
		case StopTimeout, StopIdle:
			raw.exitCode = 124
		default:
			raw.exitCode = 130
		}
		res := finalizeResult(s.cfg.MaxOutputBytes, raw)
		switch stop {
		case StopTimeout:
			return res, fmt.Errorf("%w after %s", context.DeadlineExceeded, duration.Round(time.Millisecond))
		case StopIdle:
			return res, fmt.Errorf("%w: %w (no output for %s)", ErrIdleTimeout, context.DeadlineExceeded, idleTimeout)
		case StopPrompt:
			return res, fmt.Errorf("%w: %s", ErrPromptDetected, promptHit)
		case StopAborted:
			return res, fmt.Errorf("%w: %s", ErrAborted, abortReason)
		default:
			if closedBySession {
				return res, ErrSessionClosed
			}
			if err := ctx.Err(); err != nil {
				return res, err
			}
			return res, context.Canceled
		}
	}

	if !stdoutDone || !stderrDone {
		// The shell exited (or was killed externally) before reporting the
		// command status, for example after `exit N`.
		select {
		case <-sp.exited:
		case <-time.After(500 * time.Millisecond):
		}
		code := -1
		if sp.cmd.ProcessState != nil {
			code = sp.cmd.ProcessState.ExitCode()
		}
		sp.kill()
		s.dropProc(sp)
		raw.stop = StopCompleted
		var runErr error
		if code < 0 {
			code = 1
			runErr = ErrSessionExited
		}
		raw.exitCode = code
		return finalizeResult(s.cfg.MaxOutputBytes, raw), runErr
	}

	if normalized, ok := normalizeMarkerCwd(markerCwd); ok {
		s.mu.Lock()
		s.cwd = normalized
		s.cwdTrusted = true
		s.mu.Unlock()
	} else if markerCwd != "" {
		s.mu.Lock()
		s.cwdTrusted = false
		s.mu.Unlock()
	}
	raw.stop = StopCompleted
	raw.exitCode = exitCode
	return finalizeResult(s.cfg.MaxOutputBytes, raw), nil
}

func tailBytesString(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && (s[start]&0xc0) == 0x80 {
		start++
	}
	return s[start:]
}

const maxWatchLineBytes = 4096

func updateWatchTail(tail, clean string) string {
	s := tail + clean
	if idx := strings.LastIndexAny(s, "\r\n"); idx >= 0 {
		s = s[idx+1:]
	}
	if len(s) > maxWatchLineBytes {
		start := len(s) - maxWatchLineBytes
		for start < len(s) && (s[start]&0xc0) == 0x80 {
			start++
		}
		s = s[start:]
	}
	return s
}

func normalizeMarkerCwd(cwd string) (string, bool) {
	cwd = strings.TrimRight(cwd, "\r")
	if cwd == "" {
		return "", false
	}
	if filepath.IsAbs(cwd) {
		return filepath.Clean(cwd), true
	}
	if runtime.GOOS == "windows" && len(cwd) >= 3 && cwd[0] == '/' && cwd[2] == '/' {
		drive := cwd[1]
		if (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z') {
			converted := strings.ToUpper(string(drive)) + ":" + strings.ReplaceAll(cwd[2:], "/", `\`)
			if filepath.IsAbs(converted) {
				return filepath.Clean(converted), true
			}
		}
	}
	return "", false
}

func newMarkers() (outMarker, errMarker string, err error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("shellengine: marker: %w", err)
	}
	hexID := hex.EncodeToString(b[:])
	return "__SAN_SHELLENGINE_OUT_" + hexID + "__", "__SAN_SHELLENGINE_ERR_" + hexID + "__", nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildScript(kind shellKind, command, outMarker, errMarker string) string {
	if kind == shellPowerShell {
		return buildPowerShellScript(command, outMarker, errMarker)
	}
	return buildPOSIXScript(command, outMarker, errMarker)
}

// buildPOSIXScript runs the command through eval with stdin redirected from
// /dev/null. eval executes in the current shell (so cd/export/function state
// persists) but a syntax error returns non-zero instead of terminating the
// persistent shell, and the stdin redirection stops `read` from consuming the
// protocol lines that follow. The marker line reports rc and the shell's PWD.
func buildPOSIXScript(command, outMarker, errMarker string) string {
	return "__san_shellengine_cmd=" + shellSingleQuote(command) + "\n" +
		"eval \"$__san_shellengine_cmd\" </dev/null\n" +
		"__san_shellengine_rc=$?\n" +
		"printf '\\n%s:%d:%s\\n' " + shellSingleQuote(outMarker) + " \"$__san_shellengine_rc\" \"${PWD:-$(pwd)}\"\n" +
		"printf '\\n%s:%d:%s\\n' " + shellSingleQuote(errMarker) + " \"$__san_shellengine_rc\" \"${PWD:-$(pwd)}\" >&2\n"
}

func buildPowerShellScript(command, outMarker, errMarker string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(command))
	return "$__san_shellengine_cmd = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + encoded + "'))\n" +
		"$global:LASTEXITCODE = $null\n" +
		"$__san_shellengine_ok = $true\n" +
		"try { Invoke-Expression $__san_shellengine_cmd } catch { [Console]::Error.WriteLine($_.ToString()); $__san_shellengine_ok = $false }\n" +
		"$__san_shellengine_rc = 0\n" +
		"if ($null -ne $LASTEXITCODE) { $__san_shellengine_rc = $LASTEXITCODE } elseif (-not $__san_shellengine_ok) { $__san_shellengine_rc = 1 }\n" +
		"$__san_shellengine_cwd = (Get-Location).ProviderPath\n" +
		"[Console]::Out.Write(\"`n\" + " + shellSingleQuoteDouble(outMarker) + " + \":\" + $__san_shellengine_rc + \":\" + $__san_shellengine_cwd + \"`n\")\n" +
		"[Console]::Error.Write(\"`n\" + " + shellSingleQuoteDouble(errMarker) + " + \":\" + $__san_shellengine_rc + \":\" + $__san_shellengine_cwd + \"`n\")\n"
}

// shellSingleQuoteDouble quotes a marker as a PowerShell single-quoted string.
func shellSingleQuoteDouble(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

type streamKind uint8

const (
	streamStdout streamKind = iota
	streamStderr
)

type streamEvent struct {
	kind streamKind
	data []byte
	eof  bool
}

type sessionProc struct {
	cmd      *exec.Cmd
	stdin    *os.File
	stdout   *os.File
	stderr   *os.File
	events   chan streamEvent
	exited   chan struct{}
	gone     chan struct{}
	waitErr  error
	killOnce sync.Once
}

func startSessionProc(spec shellSpec, dir string, env []string, profile sandbox.Profile, workspace string) (*sessionProc, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("shellengine: pipe: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, fmt.Errorf("shellengine: pipe: %w", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, fmt.Errorf("shellengine: pipe: %w", err)
	}
	closeAll := func() {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
	}

	cmd := exec.Command(spec.path, spec.args...)
	if profile.Enabled() {
		_, wrapped, ok, reason := wrapSandboxArgv(profile, workspace, append([]string{spec.path}, spec.args...))
		if !ok {
			closeAll()
			return nil, fmt.Errorf("shellengine: sandbox unavailable: %s", reason)
		}
		cmd = exec.Command(wrapped[0], wrapped[1:]...)
	}
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errW
	proc.DetachSession(cmd)
	if err := proc.StartGroup(cmd); err != nil {
		closeAll()
		return nil, fmt.Errorf("shellengine: start %s: %w", spec.path, err)
	}
	// The child owns the other ends now.
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()

	sp := &sessionProc{
		cmd:    cmd,
		stdin:  inW,
		stdout: outR,
		stderr: errR,
		events: make(chan streamEvent, 256),
		exited: make(chan struct{}),
		gone:   make(chan struct{}),
	}
	go func() {
		sp.waitErr = cmd.Wait()
		close(sp.exited)
	}()
	go readProcStream(sp, outR, streamStdout)
	go readProcStream(sp, errR, streamStderr)
	return sp, nil
}

func readProcStream(sp *sessionProc, f *os.File, kind streamKind) {
	buf := make([]byte, 4096)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			data := make([]byte, n)
			copy(data, buf[:n])
			select {
			case sp.events <- streamEvent{kind: kind, data: data}:
			case <-sp.gone:
				return
			}
		}
		if err != nil {
			select {
			case sp.events <- streamEvent{kind: kind, eof: true}:
			case <-sp.gone:
			}
			return
		}
	}
}

// kill terminates the shell's process group (reaching children it spawned) and
// releases the pipes. It is idempotent.
func (sp *sessionProc) kill() {
	sp.killOnce.Do(func() {
		if sp.cmd != nil && sp.cmd.Process != nil {
			select {
			case <-sp.exited:
				// Already reaped; do not signal a raw PGID that may be reused.
			default:
				if err := proc.TerminateGroup(sp.cmd, syscall.SIGKILL); err != nil {
					_ = sp.cmd.Process.Kill()
				}
			}
		}
		if sp.stdin != nil {
			_ = sp.stdin.Close()
		}
		select {
		case <-sp.exited:
		case <-time.After(2 * time.Second):
		}
		if sp.stdout != nil {
			_ = sp.stdout.Close()
		}
		if sp.stderr != nil {
			_ = sp.stderr.Close()
		}
		close(sp.gone)
	})
}

// markerScanner accumulates one stream's bytes and strips the unique
// "\n<marker>:<rc>:<cwd>\n" line that terminates a command's output.
type markerScanner struct {
	needle  []byte
	pending []byte
	rc      int
	cwd     string
	found   bool
}

func newMarkerScanner(marker string) *markerScanner {
	return &markerScanner{needle: []byte("\n" + marker + ":")}
}

func (m *markerScanner) feed(data []byte) (out []byte, done bool) {
	if m.found {
		return nil, false
	}
	m.pending = append(m.pending, data...)
	if idx := bytes.Index(m.pending, m.needle); idx >= 0 {
		rest := m.pending[idx+len(m.needle):]
		if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
			line := string(rest[:nl])
			rcStr, cwd, _ := strings.Cut(line, ":")
			rc, err := strconv.Atoi(strings.TrimSpace(rcStr))
			if err != nil {
				rc = 0
			}
			m.rc = rc
			m.cwd = cwd
			m.found = true
			out = cloneBytes(m.pending[:idx])
			m.pending = nil
			return out, true
		}
		out = cloneBytes(m.pending[:idx])
		m.pending = cloneBytes(m.pending[idx:])
		return out, false
	}
	hold := len(m.pending)
	if j := bytes.LastIndexByte(m.pending, '\n'); j >= 0 {
		tail := m.pending[j:]
		if len(tail) <= len(m.needle) && bytes.HasPrefix(m.needle, tail) {
			hold = j
		}
	}
	out = cloneBytes(m.pending[:hold])
	m.pending = cloneBytes(m.pending[hold:])
	return out, false
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return append([]byte(nil), b...)
}
