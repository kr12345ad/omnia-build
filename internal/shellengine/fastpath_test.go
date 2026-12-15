package shellengine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseSimpleCommand(t *testing.T) {
	safe := []struct {
		command string
		want    []string
	}{
		{"ls -la", []string{"ls", "-la"}},
		{"grep foo file.txt", []string{"grep", "foo", "file.txt"}},
		{`grep "foo bar" file.txt`, []string{"grep", "foo bar", "file.txt"}},
		{`cat 'a b.txt'`, []string{"cat", "a b.txt"}},
		{`echo foo\ bar`, []string{"echo", "foo bar"}},
		{`cat ""`, []string{"cat", ""}},
	}
	for _, tc := range safe {
		got, ok := parseSimpleCommand(tc.command)
		if !ok {
			t.Errorf("parseSimpleCommand(%q) rejected a simple command", tc.command)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseSimpleCommand(%q) = %#v, want %#v", tc.command, got, tc.want)
		}
	}

	unsafe := []string{
		"ls | head",
		"ls; pwd",
		"ls && pwd",
		"ls || pwd",
		"ls $(pwd)",
		"ls `pwd`",
		"ls > out.txt",
		"cat < in.txt",
		"ls *.go",
		"ls ?",
		"echo $HOME",
		`echo "x$HOME"`,
		"echo hi &",
		"ls # comment",
		"ls\npwd",
		`cat <<EOF`,
		"echo 'unclosed",
		`echo "unclosed`,
		"ls (foo)",
		"echo {a,b}",
		"echo ~",
		"echo !",
		"",
		"   ",
	}
	for _, command := range unsafe {
		if got, ok := parseSimpleCommand(command); ok {
			t.Errorf("parseSimpleCommand(%q) = %#v, want rejected", command, got)
		}
	}
}

func TestRunFastPathHandledAndFallback(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "alpha\nfoo line\n")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	handled := []string{
		"ls",
		"ls -a",
		"cat a.txt",
		"grep foo a.txt",
		"find .",
		"wc a.txt",
		"head a.txt",
	}
	for _, command := range handled {
		if _, ok := runFastPath(dir, command, DefaultMaxOutputBytes); !ok {
			t.Errorf("runFastPath(%q) not handled", command)
		}
	}
	fallback := []string{
		"ls -l",
		"cat -A a.txt",
		"grep -e foo a.txt",
		"grep --color foo a.txt",
		"find . -exec echo {} ;",
		"head --lines=1 a.txt",
		"wc --lines a.txt",
		"ls | head",
		"pwd",
		"echo hi",
		"ls *.txt",
	}
	for _, command := range fallback {
		if _, ok := runFastPath(dir, command, DefaultMaxOutputBytes); ok {
			t.Errorf("runFastPath(%q) unexpectedly handled", command)
		}
	}
}

func TestFastPathParityWithShell(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "alpha\nfoo line\nomega\n")
	writeTestFile(t, filepath.Join(dir, "b.txt"), "beta\nfoo two\n")
	writeTestFile(t, filepath.Join(dir, "sub", "c.txt"), "gamma\nfoo three\n")
	writeTestFile(t, filepath.Join(dir, ".hidden"), "hidden\nfoo\n")

	fast, err := NewPool(Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewPool fast: %v", err)
	}
	defer fast.Close()
	shellPool, err := NewPool(Config{Dir: dir, DisableFastPath: true})
	if err != nil {
		t.Fatalf("NewPool shell: %v", err)
	}
	defer shellPool.Close()

	ctx := context.Background()
	exact := []string{
		"ls",
		"ls -a",
		"ls -1",
		"ls sub",
		"cat a.txt",
		"cat a.txt b.txt",
		"cat -n a.txt",
		"grep foo a.txt",
		"grep -n foo a.txt",
		"grep foo a.txt b.txt",
		"grep -i ALPHA a.txt",
		"grep -vn foo a.txt",
		"grep -c foo a.txt",
		"grep -l foo a.txt b.txt",
		"grep -r foo sub",
	}
	for _, command := range exact {
		fastRes, err := fast.Run(ctx, command)
		if err != nil {
			t.Errorf("fast Run(%q): %v", command, err)
			continue
		}
		shellRes, err := shellPool.Run(ctx, command)
		if err != nil {
			t.Errorf("shell Run(%q): %v", command, err)
			continue
		}
		if !fastRes.FastPath {
			t.Errorf("Run(%q): FastPath = false, want true", command)
		}
		if shellRes.FastPath {
			t.Errorf("Run(%q) shell: FastPath = true, want false", command)
		}
		if fastRes.ExitCode != shellRes.ExitCode || fastRes.Stdout != shellRes.Stdout || fastRes.Stderr != shellRes.Stderr {
			t.Errorf("parity mismatch for %q:\nfast:  exit=%d stdout=%q stderr=%q\nshell: exit=%d stdout=%q stderr=%q",
				command, fastRes.ExitCode, fastRes.Stdout, fastRes.Stderr,
				shellRes.ExitCode, shellRes.Stdout, shellRes.Stderr)
		}
		if fastRes.Summary != shellRes.Summary {
			t.Errorf("summary mismatch for %q: fast=%q shell=%q", command, fastRes.Summary, shellRes.Summary)
		}
	}

	// Recursive grep order follows WalkDir lexically; compare as line sets
	// against the shell so filesystem traversal order cannot make the test
	// flaky.
	fastRes, err := fast.Run(ctx, "grep -rn foo .")
	if err != nil {
		t.Fatalf("fast grep -rn: %v", err)
	}
	shellRes, err := shellPool.Run(ctx, "grep -rn foo .")
	if err != nil {
		t.Fatalf("shell grep -rn: %v", err)
	}
	fastLines := strings.Split(strings.TrimSpace(fastRes.Stdout), "\n")
	shellLines := strings.Split(strings.TrimSpace(shellRes.Stdout), "\n")
	sort.Strings(fastLines)
	sort.Strings(shellLines)
	if !reflect.DeepEqual(fastLines, shellLines) {
		t.Errorf("recursive grep parity mismatch:\nfast:  %q\nshell: %q", fastLines, shellLines)
	}
	if fastRes.ExitCode != shellRes.ExitCode {
		t.Errorf("recursive grep exit codes differ: fast=%d shell=%d", fastRes.ExitCode, shellRes.ExitCode)
	}
}

func TestFastPathTracksSessionCwdAfterCd(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "root.txt"), "root\n")
	writeTestFile(t, filepath.Join(dir, "sub", "child.txt"), "child\n")
	pool, err := NewPool(Config{Dir: dir})
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()
	ctx := context.Background()

	cdRes, err := pool.Run(ctx, "cd sub")
	if err != nil || cdRes.ExitCode != 0 {
		t.Fatalf("cd sub = (%+v, %v)", cdRes, err)
	}
	if cdRes.FastPath {
		t.Fatal("cd must run in the shell")
	}
	lsRes, err := pool.Run(ctx, "ls")
	if err != nil {
		t.Fatalf("ls: %v", err)
	}
	if !lsRes.FastPath {
		t.Fatal("ls after cd should use fast path")
	}
	if lsRes.Stdout != "child.txt\n" {
		t.Fatalf("ls after cd = %q, want child.txt", lsRes.Stdout)
	}
	pwdRes, err := pool.Run(ctx, "pwd")
	if err != nil || strings.TrimSpace(pwdRes.Stdout) != canonicalDir(filepath.Join(dir, "sub")) {
		t.Fatalf("pwd after cd = (%q, %v), want %q", pwdRes.Stdout, err, canonicalDir(filepath.Join(dir, "sub")))
	}
}

func TestFastPathFindSubset(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "tree", "a.txt"), "a\n")
	writeTestFile(t, filepath.Join(dir, "tree", "sub", "b.txt"), "b\n")
	if err := os.MkdirAll(filepath.Join(dir, "tree", "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(command string) (string, int, string) {
		raw, ok := runFastPath(dir, command, DefaultMaxOutputBytes)
		if !ok {
			t.Fatalf("runFastPath(%q) not handled", command)
		}
		res := finalizeResult(DefaultMaxOutputBytes, raw)
		return res.Stdout, res.ExitCode, res.Stderr
	}

	out, code, _ := run("find tree")
	if code != 0 {
		t.Fatalf("find tree exit = %d", code)
	}
	wantAll := []string{"tree", "tree/a.txt", "tree/emptydir", "tree/sub", "tree/sub/b.txt"}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			got = append(got, line)
		}
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, wantAll) {
		t.Fatalf("find tree = %q, want %q", got, wantAll)
	}

	out, _, _ = run("find tree -type f")
	if got := strings.Split(strings.TrimSpace(out), "\n"); !reflect.DeepEqual(got, []string{"tree/a.txt", "tree/sub/b.txt"}) {
		t.Fatalf("find -type f = %q", got)
	}

	out, _, _ = run("find tree -name '*.txt' -type f")
	if got := strings.Split(strings.TrimSpace(out), "\n"); !reflect.DeepEqual(got, []string{"tree/a.txt", "tree/sub/b.txt"}) {
		t.Fatalf("find -name '*.txt' = %q", got)
	}

	out, _, _ = run("find tree -maxdepth 1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	sort.Strings(lines)
	wantDepth1 := []string{"tree", "tree/a.txt", "tree/emptydir", "tree/sub"}
	if !reflect.DeepEqual(lines, wantDepth1) {
		t.Fatalf("find -maxdepth 1 = %q, want %q", lines, wantDepth1)
	}

	out, _, _ = run("find tree -mindepth 1 -type d")
	lines = strings.Split(strings.TrimSpace(out), "\n")
	sort.Strings(lines)
	if !reflect.DeepEqual(lines, []string{"tree/emptydir", "tree/sub"}) {
		t.Fatalf("find -mindepth 1 -type d = %q", lines)
	}

	_, code, stderr := run("find missing")
	if code != 1 || stderr == "" {
		t.Fatalf("find missing = code %d stderr %q, want exit 1 + stderr", code, stderr)
	}
}

func TestFastPathErrors(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "alpha\n")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(command string) Result {
		t.Helper()
		raw, ok := runFastPath(dir, command, DefaultMaxOutputBytes)
		if !ok {
			t.Fatalf("runFastPath(%q) not handled", command)
		}
		return finalizeResult(DefaultMaxOutputBytes, raw)
	}

	res := run("cat nope.txt")
	if res.ExitCode == 0 || res.Stdout != "" || !strings.Contains(res.Stderr, "cat: nope.txt") {
		t.Fatalf("cat nope = %+v", res)
	}
	res = run("cat sub")
	if res.ExitCode == 0 || !strings.Contains(res.Stderr, "Is a directory") {
		t.Fatalf("cat dir = %+v", res)
	}
	res = run("grep zzz a.txt")
	if res.ExitCode != 1 || res.Stdout != "" || res.Stderr != "" {
		t.Fatalf("grep no match = %+v", res)
	}
	res = run("grep alpha a.txt")
	if res.ExitCode != 0 || res.Stdout != "alpha\n" {
		t.Fatalf("grep match = %+v", res)
	}
	res = run("grep alpha nope.txt")
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "grep: nope.txt") {
		t.Fatalf("grep missing = %+v", res)
	}
	res = run("grep alpha sub")
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "Is a directory") {
		t.Fatalf("grep dir = %+v", res)
	}
	res = run("ls nope")
	if res.ExitCode == 0 || !strings.Contains(res.Stderr, "ls: nope") {
		t.Fatalf("ls missing = %+v", res)
	}
	res = run("wc nope")
	if res.ExitCode != 1 || !strings.Contains(res.Stderr, "wc: nope") {
		t.Fatalf("wc missing = %+v", res)
	}
	res = run("head nope")
	if res.ExitCode != 1 || !strings.Contains(res.Stderr, "head: nope") {
		t.Fatalf("head missing = %+v", res)
	}
}

func TestFastPathWcAndHead(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "one two\nthree\n")

	runFast := func(command string) Result {
		t.Helper()
		raw, ok := runFastPath(dir, command, DefaultMaxOutputBytes)
		if !ok {
			t.Fatalf("runFastPath(%q) not handled", command)
		}
		return finalizeResult(DefaultMaxOutputBytes, raw)
	}

	res := runFast("wc a.txt")
	if fields := strings.Fields(res.Stdout); !reflect.DeepEqual(fields, []string{"2", "3", "14", "a.txt"}) {
		t.Fatalf("wc fields = %q", fields)
	}
	res = runFast("wc -l a.txt")
	if fields := strings.Fields(res.Stdout); !reflect.DeepEqual(fields, []string{"2", "a.txt"}) {
		t.Fatalf("wc -l fields = %q", fields)
	}
	res = runFast("wc -w a.txt")
	if fields := strings.Fields(res.Stdout); !reflect.DeepEqual(fields, []string{"3", "a.txt"}) {
		t.Fatalf("wc -w fields = %q", fields)
	}
	res = runFast("wc -c a.txt")
	if fields := strings.Fields(res.Stdout); !reflect.DeepEqual(fields, []string{"14", "a.txt"}) {
		t.Fatalf("wc -c fields = %q", fields)
	}

	for command, want := range map[string]string{
		"head -n 1 a.txt": "one two\n",
		"head -2 a.txt":   "one two\nthree\n",
		"head -c 4 a.txt": "one ",
		"head -n 0 a.txt": "",
	} {
		res := runFast(command)
		if res.ExitCode != 0 || res.Stdout != want {
			t.Errorf("%s = (%q, exit %d), want %q", command, res.Stdout, res.ExitCode, want)
		}
	}

	// Default head prints ten lines.
	var b strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	writeTestFile(t, filepath.Join(dir, "many.txt"), b.String())
	res = runFast("head many.txt")
	if got := strings.Count(res.Stdout, "\n"); got != 10 {
		t.Fatalf("head default lines = %d, want 10", got)
	}
}

func TestFastPathDisabledInPool(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.txt"), "alpha\n")
	pool, err := NewPool(Config{Dir: dir, DisableFastPath: true})
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()
	res, err := pool.Run(context.Background(), "cat a.txt")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.FastPath {
		t.Fatal("FastPath = true with DisableFastPath")
	}
	if res.Stdout != "alpha\n" {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}
