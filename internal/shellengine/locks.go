package shellengine

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ResourceKind names a class of canonical lockable resource.
type ResourceKind string

const (
	// ResourceDir is a canonical working directory (symlinks resolved).
	ResourceDir ResourceKind = "dir"
	// ResourceModule is the nearest project/module root (go.mod, package.json,
	// Cargo.toml, ...) containing the working directory.
	ResourceModule ResourceKind = "module"
	// ResourcePackageManager is a package manager (go, npm, cargo, pip, ...)
	// protecting shared caches and lockfiles from concurrent mutation.
	ResourcePackageManager ResourceKind = "pkg"
)

// LockMode is the access a command needs on a resource.
type LockMode int

const (
	// LockShared allows other shared holders concurrently.
	LockShared LockMode = iota
	// LockExclusive excludes all other holders of the resource.
	LockExclusive
)

// Resource is one lockable resource in a command's lock set.
type Resource struct {
	Kind ResourceKind
	Key  string
	Mode LockMode
}

// Locks is a keyed read/write lock table. Read-only commands take shared locks
// and proceed concurrently; mutating commands take exclusive locks and are
// serialized. Multiple resources are always acquired in canonical order, so
// commands with overlapping resource sets cannot deadlock. The zero value is
// ready to use and safe for concurrent use.
type Locks struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

// NewLocks returns an empty lock table.
func NewLocks() *Locks {
	return &Locks{locks: make(map[string]*keyLock)}
}

// Acquire classifies command relative to cwd, acquires the resources it needs,
// and returns an idempotent release function. Acquire respects ctx while
// waiting for locks.
func (l *Locks) Acquire(ctx context.Context, command, cwd string) (func(), error) {
	return l.AcquireResources(ctx, ResourcesFor(command, cwd))
}

// AcquireResources acquires an explicit resource set. Directory and module
// keys are canonicalized, duplicate keys are merged with the stricter mode,
// and resources are acquired in sorted order. The returned release function is
// idempotent. If ctx is canceled while waiting, already-acquired resources are
// released and ctx.Err() is returned.
func (l *Locks) AcquireResources(ctx context.Context, resources []Resource) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normalized := normalizeResources(resources)
	if len(normalized) == 0 {
		return func() {}, nil
	}
	held := make([]heldLock, 0, len(normalized))
	for _, res := range normalized {
		kl := l.keyLock(res.Kind, res.Key)
		exclusive := res.Mode == LockExclusive
		if err := kl.acquire(ctx, exclusive); err != nil {
			for i := len(held) - 1; i >= 0; i-- {
				held[i].lock.release(held[i].exclusive)
			}
			return nil, err
		}
		held = append(held, heldLock{lock: kl, exclusive: exclusive})
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			for i := len(held) - 1; i >= 0; i-- {
				held[i].lock.release(held[i].exclusive)
			}
		})
	}
	return release, nil
}

type heldLock struct {
	lock      *keyLock
	exclusive bool
}

func (l *Locks) keyLock(kind ResourceKind, key string) *keyLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks == nil {
		l.locks = make(map[string]*keyLock)
	}
	id := string(kind) + "\x00" + key
	kl, ok := l.locks[id]
	if !ok {
		kl = &keyLock{}
		l.locks[id] = kl
	}
	return kl
}

func normalizeResources(resources []Resource) []Resource {
	type entry struct {
		kind ResourceKind
		key  string
		mode LockMode
	}
	merged := make(map[string]*entry)
	for _, res := range resources {
		kind := res.Kind
		key := res.Key
		switch kind {
		case ResourceDir, ResourceModule:
			if key == "" {
				continue
			}
			key = canonicalDir(key)
		case ResourcePackageManager:
			key = strings.ToLower(strings.TrimSpace(key))
			if key == "" {
				continue
			}
		default:
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
		}
		id := string(kind) + "\x00" + key
		mode := res.Mode
		if existing, ok := merged[id]; ok {
			if mode == LockExclusive {
				existing.mode = LockExclusive
			}
			continue
		}
		merged[id] = &entry{kind: kind, key: key, mode: mode}
	}
	out := make([]Resource, 0, len(merged))
	for _, e := range merged {
		out = append(out, Resource{Kind: e.kind, Key: e.key, Mode: e.mode})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// keyLock is a context-aware FIFO read/write lock.
type keyLock struct {
	mu      sync.Mutex
	readers int
	writer  bool
	queue   []*lockWaiter
}

type lockWaiter struct {
	exclusive bool
	ready     chan struct{}
	granted   bool
}

func (k *keyLock) acquire(ctx context.Context, exclusive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k.mu.Lock()
	if len(k.queue) == 0 && !k.writer && (!exclusive || k.readers == 0) {
		if exclusive {
			k.writer = true
		} else {
			k.readers++
		}
		k.mu.Unlock()
		return nil
	}
	w := &lockWaiter{exclusive: exclusive, ready: make(chan struct{})}
	k.queue = append(k.queue, w)
	k.mu.Unlock()

	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		k.mu.Lock()
		if w.granted {
			k.mu.Unlock()
			k.release(exclusive)
			return ctx.Err()
		}
		for i, queued := range k.queue {
			if queued == w {
				k.queue = append(k.queue[:i], k.queue[i+1:]...)
				break
			}
		}
		k.wakeLocked()
		k.mu.Unlock()
		return ctx.Err()
	}
}

func (k *keyLock) release(exclusive bool) {
	k.mu.Lock()
	if exclusive {
		k.writer = false
	} else if k.readers > 0 {
		k.readers--
	}
	k.wakeLocked()
	k.mu.Unlock()
}

func (k *keyLock) wakeLocked() {
	for len(k.queue) > 0 {
		w := k.queue[0]
		if w.exclusive {
			if k.writer || k.readers > 0 {
				return
			}
			k.writer = true
		} else {
			if k.writer {
				return
			}
			k.readers++
		}
		w.granted = true
		close(w.ready)
		k.queue = k.queue[1:]
	}
}

// canonicalDir returns an absolute, symlink-resolved, cleaned path. If dir
// does not exist yet, the longest existing ancestor is resolved and the
// remaining components are appended.
func canonicalDir(dir string) string {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	abs = filepath.Clean(abs)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	// Resolve the longest existing parent so symlinked ancestors canonicalize
	// even for a path that does not exist yet.
	var missing []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			return filepath.Clean(real)
		}
	}
}

var moduleMarkers = []string{
	"go.mod",
	"go.work",
	"package.json",
	"Cargo.toml",
	"pyproject.toml",
	"requirements.txt",
	"Gemfile",
	"composer.json",
	"pom.xml",
	"build.gradle",
	"build.gradle.kts",
}

// findModuleRoot walks up from dir to the nearest directory holding a known
// module manifest.
func findModuleRoot(dir string) string {
	cur := canonicalDir(dir)
	for {
		for _, marker := range moduleMarkers {
			info, err := os.Stat(filepath.Join(cur, marker))
			if err == nil && !info.IsDir() {
				return cur
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

var readOnlyCommands = map[string]bool{
	"ls": true, "cat": true, "grep": true, "egrep": true, "fgrep": true,
	"find": true, "wc": true, "head": true, "tail": true, "pwd": true,
	"echo": true, "printf": true, "stat": true, "file": true, "du": true,
	"df": true, "tree": true, "uniq": true, "cut": true, "tr": true,
	"diff": true, "cmp": true, "which": true, "type": true, "basename": true,
	"dirname": true, "realpath": true, "readlink": true, "test": true,
	"[": true, "true": true, "false": true, "cd": true, "export": true,
	"set": true, "unset": true, "alias": true, "sleep": true, "seq": true,
	"date": true, "uname": true, "whoami": true, "id": true, "printenv": true,
}

var gitReadOnlySubcommands = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "rev-parse": true,
	"ls-files": true, "ls-tree": true, "blame": true, "describe": true,
	"shortlog": true, "grep": true, "cat-file": true, "merge-base": true,
	"name-rev": true, "check-ignore": true, "count-objects": true,
}

var packageManagerAliases = map[string]string{
	"go": "go", "npm": "npm", "npx": "npm", "yarn": "yarn", "pnpm": "pnpm",
	"bun": "bun", "cargo": "cargo", "pip": "pip", "pip3": "pip", "uv": "uv",
	"poetry": "poetry", "pipenv": "pipenv", "conda": "conda", "gem": "gem",
	"bundle": "bundler", "bundler": "bundler", "composer": "composer",
	"brew": "brew", "apt": "apt", "apt-get": "apt", "dpkg": "dpkg",
	"apk": "apk", "pacman": "pacman", "dotnet": "dotnet", "mvn": "maven",
	"gradle": "gradle", "gradlew": "gradle",
}

var packageManagerReadOnlySubcommands = map[string]map[string]bool{
	"go":       {"version": true, "env": true, "list": true, "doc": true, "help": true, "bug": true},
	"npm":      {"ls": true, "list": true, "view": true, "info": true, "show": true, "outdated": true, "help": true, "explain": true, "why": true, "search": true, "ping": true, "doctor": true},
	"yarn":     {"list": true, "ls": true, "why": true, "info": true, "outdated": true, "help": true, "version": true},
	"pnpm":     {"list": true, "ls": true, "why": true, "info": true, "outdated": true, "help": true, "version": true},
	"bun":      {"help": true, "version": true},
	"cargo":    {"metadata": true, "search": true, "tree": true, "help": true, "version": true, "locate-project": true, "pkgid": true},
	"pip":      {"list": true, "show": true, "freeze": true, "check": true, "search": true, "help": true, "inspect": true, "index": true, "debug": true},
	"uv":       {"help": true, "version": true},
	"poetry":   {"show": true, "check": true, "search": true, "help": true, "version": true, "about": true},
	"pipenv":   {"check": true, "graph": true, "help": true, "version": true},
	"conda":    {"list": true, "info": true, "search": true, "help": true, "version": true},
	"gem":      {"list": true, "search": true, "info": true, "help": true, "environment": true, "contents": true, "dependency": true, "specification": true},
	"bundler":  {"list": true, "show": true, "check": true, "info": true, "help": true, "version": true},
	"composer": {"show": true, "info": true, "search": true, "help": true, "version": true, "licenses": true, "outdated": true, "depends": true, "validate": true},
	"brew":     {"list": true, "info": true, "search": true, "help": true, "outdated": true, "deps": true, "config": true, "doctor": true, "--version": true, "--prefix": true},
	"apt":      {"list": true, "search": true, "show": true, "policy": true, "depends": true, "rdepends": true, "help": true, "--version": true},
	"dpkg":     {"-l": true, "-s": true, "--get-selections": true, "--list": true, "--status": true, "--version": true},
	"apk":      {"info": true, "search": true, "list": true, "policy": true, "dot": true, "version": true, "help": true},
	"pacman":   {"-q": true, "-qs": true, "-qi": true, "-qo": true, "--version": true, "--help": true},
	"dotnet":   {"list": true, "search": true, "help": true, "--info": true, "--version": true, "--list-sdks": true, "--list-runtimes": true},
	"maven":    {"help": true, "--version": true, "-v": true},
	"gradle":   {"help": true, "--version": true, "-v": true, "tasks": true, "projects": true, "dependencies": true},
}

// ResourcesFor classifies command relative to cwd and returns the canonical
// resource set it needs. Recognized read-only commands (and compound commands
// whose segments are all recognized read-only commands without redirections)
// take shared directory and module locks. Unknown, mutating, or unparsed
// compound commands are conservatively treated as mutating (exclusive
// directory and module locks), and package-manager mutations also take an
// exclusive package-manager lock.
func ResourcesFor(command, cwd string) []Resource {
	dir := canonicalDir(cwd)
	module := findModuleRoot(dir)

	readOnly, managers := classifyCommand(command)

	dirMode, moduleMode := LockExclusive, LockExclusive
	if readOnly {
		dirMode, moduleMode = LockShared, LockShared
	}
	resources := []Resource{{Kind: ResourceDir, Key: dir, Mode: dirMode}}
	if module != "" {
		resources = append(resources, Resource{Kind: ResourceModule, Key: module, Mode: moduleMode})
	}
	for _, manager := range managers {
		resources = append(resources, Resource{Kind: ResourcePackageManager, Key: manager, Mode: LockExclusive})
	}
	return normalizeResources(resources)
}

// classifyCommand classifies a simple or compound command. A compound command
// is read-only only when every segment is a recognized read-only command;
// redirections, substitutions, and unknown commands fall back to mutating.
func classifyCommand(command string) (readOnly bool, managers []string) {
	if tokens, ok := parseSimpleCommand(command); ok {
		return classifyTokens(tokens)
	}
	seen := make(map[string]bool)
	addManagers := func(ms []string) {
		for _, m := range ms {
			if !seen[m] {
				seen[m] = true
				managers = append(managers, m)
			}
		}
	}
	addManagers(loosePackageManagers(command))
	segments := splitCommandSegments(command)
	if len(segments) == 0 {
		return false, managers
	}
	allReadOnly := true
	for _, segment := range segments {
		tokens, ok := parseSimpleCommand(segment)
		if !ok {
			allReadOnly = false
			continue
		}
		segReadOnly, segManagers := classifyTokens(tokens)
		if !segReadOnly {
			allReadOnly = false
		}
		addManagers(segManagers)
	}
	return allReadOnly && len(managers) == 0, managers
}

func classifyTokens(tokens []string) (readOnly bool, managers []string) {
	if len(tokens) == 0 || isAssignmentWord(tokens[0]) {
		return false, nil
	}
	name := commandBase(tokens[0])
	if name == "git" {
		sub := firstNonFlag(tokens[1:])
		return gitReadOnlySubcommands[sub], nil
	}
	if manager, ok := packageManagerAliases[name]; ok {
		if packageManagerIsReadOnly(manager, tokens[1:]) {
			return true, nil
		}
		return false, []string{manager}
	}
	if readOnlyCommands[name] {
		return true, nil
	}
	return false, nil
}

func packageManagerIsReadOnly(manager string, args []string) bool {
	verbs := packageManagerReadOnlySubcommands[manager]
	if len(verbs) == 0 {
		return false
	}
	sub := firstNonFlag(args)
	if sub != "" && verbs[sub] {
		return true
	}
	for _, arg := range args {
		if arg == "--version" || arg == "-V" || arg == "--help" || arg == "-h" {
			return true
		}
		if arg == "-v" && manager != "go" && manager != "maven" && manager != "gradle" {
			return true
		}
	}
	// pipenv/pacman/dpkg read-only forms use flags as their verb.
	if sub == "" {
		for _, arg := range args {
			if verbs[arg] {
				return true
			}
		}
	}
	return false
}

func firstNonFlag(args []string) string {
	for _, arg := range args {
		if arg == "--" {
			return ""
		}
		if arg != "" && !strings.HasPrefix(arg, "-") {
			return arg
		}
	}
	return ""
}

// loosePackageManagers scans each command segment of a compound command for a
// mutating package manager invocation.
func loosePackageManagers(command string) []string {
	segments := splitCommandSegments(command)
	seen := make(map[string]bool)
	var out []string
	for _, segment := range segments {
		fields := strings.Fields(segment)
		if len(fields) == 0 {
			continue
		}
		name := commandBase(strings.Trim(fields[0], `"'`))
		manager, ok := packageManagerAliases[name]
		if !ok {
			continue
		}
		if packageManagerIsReadOnly(manager, fields[1:]) {
			continue
		}
		if !seen[manager] {
			seen[manager] = true
			out = append(out, manager)
		}
	}
	return out
}

func splitCommandSegments(command string) []string {
	var segments []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segments = append(segments, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch c {
		case ';', '\n', '(', ')':
			flush()
		case '&', '|':
			flush()
			if i+1 < len(command) && command[i+1] == c {
				i++
			}
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return segments
}

func commandBase(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}
