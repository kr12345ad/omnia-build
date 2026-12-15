package shellengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mustAcquire(t *testing.T, l *Locks, ctx context.Context, command, dir string) func() {
	t.Helper()
	release, err := l.Acquire(ctx, command, dir)
	if err != nil {
		t.Fatalf("Acquire(%q, %q): %v", command, dir, err)
	}
	return release
}

func expectBlocked(t *testing.T, l *Locks, command, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	release, err := l.Acquire(ctx, command, dir)
	if err == nil {
		release()
		t.Fatalf("Acquire(%q, %q) unexpectedly succeeded while resource was held", command, dir)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Acquire(%q, %q) error = %v, want DeadlineExceeded", command, dir, err)
	}
}

func expectImmediate(t *testing.T, l *Locks, command, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := l.Acquire(ctx, command, dir)
	if err != nil {
		t.Fatalf("Acquire(%q, %q) blocked unexpectedly: %v", command, dir, err)
	}
	release()
}

func TestLocksReadOnlyConcurrent(t *testing.T) {
	l := NewLocks()
	dir := t.TempDir()
	release := mustAcquire(t, l, context.Background(), "ls", dir)
	defer release()
	// A second read-only command on the same directory acquires while the
	// first shared lock is still held.
	expectImmediate(t, l, "grep foo file.txt", dir)
	expectImmediate(t, l, "cat file.txt", dir)
}

func TestLocksMutatingSerialized(t *testing.T) {
	l := NewLocks()
	dir := t.TempDir()
	release := mustAcquire(t, l, context.Background(), "touch out.txt", dir)
	expectBlocked(t, l, "rm -rf build", dir)
	expectBlocked(t, l, "touch other.txt", dir)
	release()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release2, err := l.Acquire(ctx, "rm -rf build", dir)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	release2()
}

func TestLocksMutatingBlocksRead(t *testing.T) {
	l := NewLocks()
	dir := t.TempDir()
	release := mustAcquire(t, l, context.Background(), "touch out.txt", dir)
	expectBlocked(t, l, "ls", dir)
	expectBlocked(t, l, "cat file.txt", dir)
	release()
	expectImmediate(t, l, "ls", dir)
}

func TestLocksDifferentDirectoriesConcurrent(t *testing.T) {
	l := NewLocks()
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	if findModuleRoot(dirA) != "" || findModuleRoot(dirB) != "" {
		t.Skip("temp directory lies inside a module root")
	}
	release := mustAcquire(t, l, context.Background(), "touch out.txt", dirA)
	defer release()
	expectImmediate(t, l, "ls", dirB)
	expectImmediate(t, l, "mkdir sub", dirB)
}

func TestLocksCanonicalPathAndSymlink(t *testing.T) {
	l := NewLocks()
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	release := mustAcquire(t, l, context.Background(), "touch out.txt", sub)
	defer release()
	expectBlocked(t, l, "ls", filepath.Join(base, "sub", "..", "sub"))
	expectBlocked(t, l, "ls", link)
}

func TestLocksModuleResourceSharedAcrossSubdirs(t *testing.T) {
	l := NewLocks()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	release := mustAcquire(t, l, context.Background(), "go get example.com/dep", root)
	defer release()
	// Different directory, same module: the module lock conflicts.
	expectBlocked(t, l, "ls", sub)
	// Another module-aware mutation in the same module also conflicts even
	// after the directory belongs to a different subtree.
	expectBlocked(t, l, "go mod tidy", sub)
}

func TestLocksPackageManagerGlobalAcrossDirectories(t *testing.T) {
	l := NewLocks()
	dirA := t.TempDir()
	dirB := t.TempDir()
	if findModuleRoot(dirA) != "" || findModuleRoot(dirB) != "" {
		t.Skip("temp directory lies inside a module root")
	}
	release := mustAcquire(t, l, context.Background(), "npm install", dirA)
	defer release()
	// Unrelated directory read is unaffected.
	expectImmediate(t, l, "ls", dirB)
	// Package manager mutations serialize through the shared pkg:npm lock
	// even in different directories.
	expectBlocked(t, l, "npm ci", dirB)
}

func TestLocksContextCancellationWhileWaiting(t *testing.T) {
	l := NewLocks()
	dir := t.TempDir()
	release := mustAcquire(t, l, context.Background(), "touch out.txt", dir)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		rel, err := l.Acquire(ctx, "mkdir x", dir)
		if err == nil {
			rel()
		}
		done <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Acquire error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting Acquire did not return after cancel")
	}
}

func TestLocksAcquireResourcesMergeAndIdempotentRelease(t *testing.T) {
	l := NewLocks()
	dir := t.TempDir()
	// Duplicate shared+exclusive resource for the same canonical dir collapses
	// to exclusive.
	release, err := l.AcquireResources(context.Background(), []Resource{
		{Kind: ResourceDir, Key: dir, Mode: LockShared},
		{Kind: ResourceDir, Key: filepath.Join(dir, "."), Mode: LockExclusive},
	})
	if err != nil {
		t.Fatalf("AcquireResources: %v", err)
	}
	expectBlocked(t, l, "ls", dir)
	release()
	release() // idempotent
	expectImmediate(t, l, "ls", dir)
}

func TestResourcesForClassification(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name         string
		command      string
		wantMode     LockMode
		wantManager  string
		wantDirCount int // 1 if ResourcesFor includes module
	}{
		{"ls readonly", "ls -la", LockShared, "", 1},
		{"grep readonly", "grep -rn foo .", LockShared, "", 1},
		{"echo readonly", "echo hello", LockShared, "", 1},
		{"cd readonly", "cd sub", LockShared, "", 1},
		{"touch mutating", "touch out.txt", LockExclusive, "", 1},
		{"compound mutating", "cd sub && touch out.txt", LockExclusive, "", 1},
		{"go get mutating pkg", "go get example.com/dep", LockExclusive, "go", 1},
		{"go mod tidy mutating pkg", "go mod tidy", LockExclusive, "go", 1},
		{"go version readonly", "go version", LockShared, "", 1},
		{"npm install mutating pkg", "npm install", LockExclusive, "npm", 1},
		{"npm ls readonly", "npm ls", LockShared, "", 1},
		{"git status readonly", "git status", LockShared, "", 1},
		{"git commit mutating", "git commit -m x", LockExclusive, "", 1},
		{"compound go get detects pkg", "cd sub && go get example.com/dep", LockExclusive, "go", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resources := ResourcesFor(tc.command, root)
			var dirRes, moduleRes, pkgRes *Resource
			for i := range resources {
				switch resources[i].Kind {
				case ResourceDir:
					dirRes = &resources[i]
				case ResourceModule:
					moduleRes = &resources[i]
				case ResourcePackageManager:
					pkgRes = &resources[i]
				}
			}
			if dirRes == nil {
				t.Fatal("missing dir resource")
			}
			if dirRes.Mode != tc.wantMode {
				t.Fatalf("dir mode = %v, want %v", dirRes.Mode, tc.wantMode)
			}
			if moduleRes == nil {
				t.Fatal("missing module resource")
			}
			if moduleRes.Mode != tc.wantMode {
				t.Fatalf("module mode = %v, want %v", moduleRes.Mode, tc.wantMode)
			}
			if tc.wantManager == "" {
				if pkgRes != nil {
					t.Fatalf("unexpected pkg resource: %+v", *pkgRes)
				}
			} else {
				if pkgRes == nil || pkgRes.Key != tc.wantManager || pkgRes.Mode != LockExclusive {
					t.Fatalf("pkg resource = %+v, want key %q exclusive", pkgRes, tc.wantManager)
				}
			}
		})
	}
}
