package shellengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestPool(t *testing.T, cfg Config) *Pool {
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
	pool, err := NewPool(cfg)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func TestPoolSizeClamped(t *testing.T) {
	pSmall := newTestPool(t, Config{Size: 1})
	if got := pSmall.Size(); got != MinPoolSize {
		t.Fatalf("Size(1) -> %d, want %d", got, MinPoolSize)
	}
	pLarge := newTestPool(t, Config{Size: 10})
	if got := pLarge.Size(); got != MaxPoolSize {
		t.Fatalf("Size(10) -> %d, want %d", got, MaxPoolSize)
	}
	pExplicit := newTestPool(t, Config{Size: 3})
	if got := pExplicit.Size(); got != 3 {
		t.Fatalf("Size(3) -> %d, want 3", got)
	}
}

func TestPoolDefaultConfigUsable(t *testing.T) {
	pool, err := NewPool()
	if err != nil {
		t.Fatalf("NewPool(): %v", err)
	}
	defer pool.Close()
	res, err := pool.Run(context.Background(), "echo default-config")
	if err != nil || res.ExitCode != 0 || res.Stdout != "default-config\n" {
		t.Fatalf("Run = (%+v, %v)", res, err)
	}
}

func TestPoolSequentialStateSticky(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	pool := newTestPool(t, Config{Dir: dir, Size: 2})
	ctx := context.Background()

	res, err := pool.Run(ctx, "cd sub")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("cd sub = (%+v, %v)", res, err)
	}
	res, err = pool.Run(ctx, "pwd")
	if err != nil || strings.TrimSpace(res.Stdout) != canonicalDir(filepath.Join(dir, "sub")) {
		t.Fatalf("pwd = (%q, %v), want %q", res.Stdout, err, canonicalDir(filepath.Join(dir, "sub")))
	}
	res, err = pool.Run(ctx, "export SAN_POOL_TEST=sticky")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("export = (%+v, %v)", res, err)
	}
	res, err = pool.Run(ctx, "echo $SAN_POOL_TEST")
	if err != nil || res.Stdout != "sticky\n" {
		t.Fatalf("echo var = (%q, %v)", res.Stdout, err)
	}
	res, err = pool.Run(ctx, "ls")
	if err != nil || !res.FastPath || strings.TrimSpace(res.Stdout) != "" {
		t.Fatalf("ls in empty sub dir = (%+v, %v)", res, err)
	}
}

func TestPoolConcurrentUsesMultipleSessions(t *testing.T) {
	pool := newTestPool(t, Config{Size: 2, PromptGrace: -1})
	ctx := context.Background()
	start := time.Now()
	var wg sync.WaitGroup
	results := make([]Result, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := "sleep 0.5; echo done-" + string(rune('a'+i))
			results[i], errs[i] = pool.Run(ctx, cmd)
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("run %d error: %v", i, errs[i])
		}
		if results[i].ExitCode != 0 || !strings.Contains(results[i].Stdout, "done-") {
			t.Fatalf("run %d result = %+v", i, results[i])
		}
	}
	if elapsed >= 950*time.Millisecond {
		t.Fatalf("two 0.5s commands took %v; expected parallel execution on 2 sessions", elapsed)
	}
}

func TestPoolTimeoutReplacesSessionAndRecovers(t *testing.T) {
	dir := t.TempDir()
	pool := newTestPool(t, Config{Dir: dir, Size: 2, PromptGrace: -1})
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
	defer cancel()
	res, err := pool.Run(ctx, "sleep 5")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want DeadlineExceeded", err)
	}
	if res.Stop != StopTimeout || !res.TimedOut {
		t.Fatalf("result = %+v", res)
	}
	if pool.Size() != 2 {
		t.Fatalf("pool size after timeout = %d, want 2", pool.Size())
	}
	res, err = pool.Run(context.Background(), "echo pool-recovered")
	if err != nil || res.ExitCode != 0 || res.Stdout != "pool-recovered\n" {
		t.Fatalf("Run after timeout = (%+v, %v)", res, err)
	}
	res, err = pool.Run(context.Background(), "pwd")
	if err != nil || strings.TrimSpace(res.Stdout) != canonicalDir(dir) {
		t.Fatalf("pwd after recovery = (%q, %v), want %q", res.Stdout, err, canonicalDir(dir))
	}
}

func TestPoolPromptAndAbortRecover(t *testing.T) {
	pool := newTestPool(t, Config{Size: 2, PromptGrace: 80 * time.Millisecond})
	ctx := context.Background()
	res, err := pool.Run(ctx, "printf 'Continue? [y/N] '; sleep 5")
	if !errors.Is(err, ErrPromptDetected) || res.Stop != StopPrompt {
		t.Fatalf("prompt Run = (%+v, %v)", res, err)
	}
	stream, err := PatternStream("FATAL:")
	if err != nil {
		t.Fatal(err)
	}
	res, err = pool.RunWithStream(ctx, `echo "FATAL: nope"; sleep 5`, stream)
	if !errors.Is(err, ErrAborted) || res.Stop != StopAborted {
		t.Fatalf("abort Run = (%+v, %v)", res, err)
	}
	if pool.Size() != 2 {
		t.Fatalf("pool size = %d, want 2", pool.Size())
	}
	res, err = pool.Run(ctx, "echo healthy")
	if err != nil || res.Stdout != "healthy\n" || res.ExitCode != 0 {
		t.Fatalf("recovery Run = (%+v, %v)", res, err)
	}
}

func TestPoolUsesSharedLocks(t *testing.T) {
	dir := t.TempDir()
	if findModuleRoot(dir) != "" {
		t.Skip("temp directory lies inside a module root")
	}
	locks := NewLocks()
	pool := newTestPool(t, Config{Dir: dir, Size: 2, Locks: locks, PromptGrace: -1})
	if pool.Locks() != locks {
		t.Fatal("Pool.Locks did not return shared table")
	}
	release, err := locks.Acquire(context.Background(), "touch blocked.txt", dir)
	if err != nil {
		t.Fatalf("external Acquire: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	res, err := pool.Run(ctx, "ls")
	if !errors.Is(err, context.DeadlineExceeded) {
		release()
		t.Fatalf("pool.Run while locked error = %v, want DeadlineExceeded (res=%+v)", err, res)
	}
	if res.Stop != StopTimeout {
		release()
		t.Fatalf("res.Stop = %q, want timeout", res.Stop)
	}
	release()
	res, err = pool.Run(context.Background(), "ls")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("pool.Run after release = (%+v, %v)", res, err)
	}
}

func TestPoolDisableLocks(t *testing.T) {
	dir := t.TempDir()
	pool := newTestPool(t, Config{Dir: dir, DisableLocks: true})
	if pool.Locks() != nil {
		t.Fatal("Locks() should be nil when DisableLocks is set")
	}
	res, err := pool.Run(context.Background(), "ls")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Run = (%+v, %v)", res, err)
	}
}

func TestPoolCloseIdempotentAndRunAfterClose(t *testing.T) {
	pool := newTestPool(t, Config{Size: 2})
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	res, err := pool.Run(context.Background(), "echo hi")
	if !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("Run after Close error = %v, want ErrPoolClosed", err)
	}
	if !strings.Contains(res.Summary, "pool closed") {
		t.Fatalf("result = %+v", res)
	}
}

func TestPoolCloseInterruptsRunningCommands(t *testing.T) {
	pool := newTestPool(t, Config{Size: 2, PromptGrace: -1})
	done := make(chan error, 1)
	go func() {
		_, err := pool.Run(context.Background(), "sleep 5")
		done <- err
	}()
	time.Sleep(120 * time.Millisecond)
	_ = pool.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error from Run interrupted by Close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after Pool.Close")
	}
}
