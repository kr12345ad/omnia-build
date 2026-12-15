package shellengine

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"
)

// Pool owns 2-4 warm persistent shell sessions. Sequential calls to Run are
// sticky to the most recently completed session so cd/export state carries
// from one command to the next; concurrent calls use the other warm sessions
// in parallel. Resource locks serialize mutating commands sharing canonical
// resources, and simple read-only commands are served in-process by Go fast
// paths.
type Pool struct {
	cfg   Config
	spec  shellSpec
	locks *Locks

	mu       sync.Mutex
	sessions []*Session
	last     *Session
	closed   bool
	notify   chan struct{}
}

// NewPool starts a Pool with warm sessions. An optional Config may be supplied;
// otherwise defaults are used. Size is clamped to [2, 4].
func NewPool(configs ...Config) (*Pool, error) {
	cfg := firstConfig(configs)
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	spec, err := resolveShellSpec(normalized.Shell)
	if err != nil {
		return nil, err
	}
	p := &Pool{cfg: normalized, spec: spec, notify: make(chan struct{})}
	if !normalized.DisableLocks {
		p.locks = normalized.Locks
		if p.locks == nil {
			p.locks = NewLocks()
		}
	}
	for i := 0; i < normalized.Size; i++ {
		sess, err := newSessionWithSpec(normalized, spec, normalized.Dir)
		if err != nil {
			for _, started := range p.sessions {
				_ = started.Close()
			}
			return nil, err
		}
		p.sessions = append(p.sessions, sess)
	}
	return p, nil
}

// Size returns the number of warm sessions currently in the pool.
func (p *Pool) Size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// Locks returns the pool's lock table (nil when locking is disabled).
func (p *Pool) Locks() *Locks {
	return p.locks
}

func (p *Pool) broadcastLocked() {
	close(p.notify)
	p.notify = make(chan struct{})
}

func (p *Pool) removeSessionLocked(sess *Session) {
	for i, s := range p.sessions {
		if s == sess {
			p.sessions = append(p.sessions[:i], p.sessions[i+1:]...)
			break
		}
	}
	if p.last == sess {
		p.last = nil
	}
}

func (p *Pool) acquire(ctx context.Context) (*Session, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, ErrPoolClosed
		}
		var pick *Session
		try := func(s *Session) bool {
			if s == nil || s.busy || !s.Alive() {
				return false
			}
			pick = s
			return true
		}
		if !try(p.last) {
			for _, s := range p.sessions {
				if try(s) {
					break
				}
			}
		}
		if pick != nil {
			pick.busy = true
			p.mu.Unlock()
			return pick, nil
		}
		// Replace an idle dead session eagerly instead of waiting forever.
		var dead *Session
		for _, s := range p.sessions {
			if !s.busy && !s.Alive() {
				dead = s
				break
			}
		}
		if dead != nil {
			dir := dead.Cwd()
			p.removeSessionLocked(dead)
			p.mu.Unlock()
			_ = dead.Close()
			replacement, err := newSessionWithSpec(p.cfg, p.spec, sessionStartDir(p.cfg.Dir, dir))
			if err != nil {
				p.mu.Lock()
				p.broadcastLocked()
				p.mu.Unlock()
				return nil, err
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				_ = replacement.Close()
				return nil, ErrPoolClosed
			}
			p.sessions = append(p.sessions, replacement)
			p.last = replacement
			p.broadcastLocked()
			p.mu.Unlock()
			continue
		}
		wait := p.notify
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func (p *Pool) release(sess *Session) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = sess.Close()
		return
	}
	if sess.Alive() {
		sess.busy = false
		p.last = sess
		p.broadcastLocked()
		p.mu.Unlock()
		return
	}
	// Dead after a timeout, prompt, abort, or shell exit: replace it so the
	// pool stays warm.
	dir := sess.Cwd()
	p.removeSessionLocked(sess)
	p.broadcastLocked()
	p.mu.Unlock()
	_ = sess.Close()

	replacement, err := newSessionWithSpec(p.cfg, p.spec, sessionStartDir(p.cfg.Dir, dir))
	if err != nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = replacement.Close()
		return
	}
	p.sessions = append(p.sessions, replacement)
	p.last = replacement
	p.broadcastLocked()
	p.mu.Unlock()
}

func sessionStartDir(fallback, candidate string) string {
	if candidate != "" {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return fallback
}

// Run executes command on a warm session (or a Go fast path for simple
// read-only commands) and returns a compacted, exit-code-aware Result.
// Resource locks are acquired around the whole execution. Command failures
// (non-zero exit) are reported in the Result with err == nil; timeout, idle,
// prompt, abort, cancellation, and closed-pool errors match the errors
// documented on Session.Run.
func (p *Pool) Run(ctx context.Context, command string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	sess, err := p.acquire(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrPoolClosed) {
			res := canceledResult(command, err, p.cfg.MaxOutputBytes, time.Since(start))
			if errors.Is(err, ErrPoolClosed) {
				res.Summary = "pool closed"
				res.Delta = res.Summary
				res.Stop = StopCanceled
			}
			return res, err
		}
		return Result{Command: command}, err
	}

	cwd, trusted := sess.cwdState()
	var releaseLock func()
	if p.locks != nil {
		releaseLock, err = p.locks.Acquire(ctx, command, cwd)
		if err != nil {
			p.release(sess)
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return canceledResult(command, err, p.cfg.MaxOutputBytes, time.Since(start)), err
			}
			return Result{Command: command}, err
		}
	}

	if !p.cfg.DisableFastPath && trusted {
		if raw, ok := runFastPath(cwd, command, p.cfg.MaxOutputBytes); ok {
			raw.duration = time.Since(start)
			res := finalizeResult(p.cfg.MaxOutputBytes, raw)
			res.Cwd = cwd
			if releaseLock != nil {
				releaseLock()
			}
			p.release(sess)
			return res, nil
		}
	}

	res, runErr := sess.Run(ctx, command)
	res.Cwd = sess.Cwd()
	if releaseLock != nil {
		releaseLock()
	}
	p.release(sess)
	if runErr != nil && (errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded)) && res.Stop == StopCanceled {
		// Context cancellation surfaced from Session.Run has already been
		// finalized with the right stop reason; return it unchanged.
		return res, runErr
	}
	return res, runErr
}

// Close terminates every session in the pool. It is idempotent; later Run
// calls return ErrPoolClosed.
func (p *Pool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	sessions := append([]*Session(nil), p.sessions...)
	p.sessions = nil
	p.last = nil
	p.broadcastLocked()
	p.mu.Unlock()
	var firstErr error
	for _, sess := range sessions {
		if err := sess.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
