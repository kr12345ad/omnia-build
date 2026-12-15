package lsp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type languageServer struct {
	servers     []ServerConfig
	rootMarkers []string
}

var defaultLanguageServers = map[string]languageServer{
	".go": {
		servers:     []ServerConfig{{Command: "gopls", Args: []string{"serve"}, LanguageID: "go"}},
		rootMarkers: []string{"go.mod", "go.work", ".git"},
	},
	".ts": {
		servers: []ServerConfig{
			{Command: "typescript-language-server", Args: []string{"--stdio"}, LanguageID: "typescript"},
		},
		rootMarkers: []string{"tsconfig.json", "package.json", "jsconfig.json", ".git"},
	},
	".tsx": {
		servers: []ServerConfig{
			{Command: "typescript-language-server", Args: []string{"--stdio"}, LanguageID: "typescriptreact"},
		},
		rootMarkers: []string{"tsconfig.json", "package.json", "jsconfig.json", ".git"},
	},
	".py": {
		servers: []ServerConfig{
			{Command: "pyright-langserver", Args: []string{"--stdio"}, LanguageID: "python"},
			{Command: "pylsp", Args: nil, LanguageID: "python"},
		},
		rootMarkers: []string{"pyproject.toml", "setup.py", "requirements.txt", "pyrightconfig.json", ".git"},
	},
	".rs": {
		servers:     []ServerConfig{{Command: "rust-analyzer", LanguageID: "rust"}},
		rootMarkers: []string{"Cargo.toml", ".git"},
	},
	".c": {
		servers:     []ServerConfig{{Command: "clangd", LanguageID: "cpp"}},
		rootMarkers: []string{"compile_commands.json", "CMakeLists.txt", "Makefile", ".git"},
	},
	".java": {
		servers:     []ServerConfig{{Command: "jdtls", LanguageID: "java"}},
		rootMarkers: []string{"pom.xml", "build.gradle", "build.gradle.kts", ".git"},
	},
}

func init() {
	tsJS := languageServer{
		servers: []ServerConfig{
			{Command: "typescript-language-server", Args: []string{"--stdio"}, LanguageID: "javascript"},
		},
		rootMarkers: []string{"jsconfig.json", "package.json", "tsconfig.json", ".git"},
	}
	for _, ext := range []string{".js", ".mjs", ".cjs", ".jsx"} {
		defaultLanguageServers[ext] = tsJS
	}
	python := defaultLanguageServers[".py"]
	for _, ext := range []string{".pyi"} {
		defaultLanguageServers[ext] = python
	}
	c := defaultLanguageServers[".c"]
	for _, ext := range []string{".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh"} {
		defaultLanguageServers[ext] = c
	}
}

// Manager owns warm language-server processes keyed by server + root.
type Manager struct {
	mu      sync.Mutex
	clients map[string]*Client
	servers map[string]ServerConfig
	closed  bool
}

// NewManager creates an empty language-server manager.
func NewManager() *Manager {
	return &Manager{
		clients: make(map[string]*Client),
		servers: make(map[string]ServerConfig),
	}
}

var (
	defaultManagerOnce sync.Once
	defaultManager     *Manager
)

// Default returns the process-wide language-server manager.
func Default() *Manager {
	defaultManagerOnce.Do(func() { defaultManager = NewManager() })
	return defaultManager
}

// Register overrides the server used for a file extension (for example ".go").
func (m *Manager) Register(ext string, cfg ServerConfig) {
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.servers[strings.ToLower(ext)] = cfg
}

func (m *Manager) serverFor(ext string) (languageServer, bool) {
	m.mu.Lock()
	override, hasOverride := m.servers[ext]
	m.mu.Unlock()
	def, ok := defaultLanguageServers[ext]
	if !ok && !hasOverride {
		return languageServer{}, false
	}
	if hasOverride {
		return languageServer{
			servers:     []ServerConfig{override},
			rootMarkers: def.rootMarkers,
		}, true
	}
	return def, true
}

func executableAvailable(cmd string) bool {
	if cmd == "" {
		return false
	}
	if filepath.IsAbs(cmd) || strings.ContainsRune(cmd, filepath.Separator) {
		info, err := os.Stat(cmd)
		return err == nil && !info.IsDir()
	}
	_, err := exec.LookPath(cmd)
	return err == nil
}

func findRoot(start string, markers []string) (string, bool) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return start, false
	}
	for {
		for _, marker := range markers {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return dir, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return start, false
		}
		dir = parent
	}
}

type resolvedServer struct {
	cfg      ServerConfig
	root     string
	language string
}

func (m *Manager) resolve(path string, requireProject bool) (resolvedServer, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return resolvedServer{}, err
	}
	abs = filepath.Clean(abs)
	ext := strings.ToLower(filepath.Ext(abs))
	ls, ok := m.serverFor(ext)
	if !ok {
		return resolvedServer{}, fmt.Errorf("%w: %s", ErrServerUnavailable, ext)
	}
	root, found := findRoot(filepath.Dir(abs), ls.rootMarkers)
	if requireProject && !found {
		return resolvedServer{}, ErrNoProject
	}
	if !found {
		root = filepath.Dir(abs)
	}
	for _, cfg := range ls.servers {
		if !executableAvailable(cfg.Command) {
			continue
		}
		return resolvedServer{cfg: cfg, root: root, language: languageIDForPath(abs)}, nil
	}
	return resolvedServer{}, fmt.Errorf("%w: %s", ErrServerUnavailable, ext)
}

func (m *Manager) client(ctx context.Context, path string, requireProject bool) (*Client, string, error) {
	resolved, err := m.resolve(path, requireProject)
	if err != nil {
		return nil, "", err
	}
	key := resolved.cfg.Command + "\x00" + strings.Join(resolved.cfg.Args, "\x00") + "\x00" + resolved.root
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, "", ErrClientClosed
	}
	if existing := m.clients[key]; existing != nil && !existing.Closed() {
		m.mu.Unlock()
		return existing, resolved.root, nil
	}
	delete(m.clients, key)
	m.mu.Unlock()

	client, err := startClient(ctx, resolved.cfg, resolved.root)
	if err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = client.Close()
		return nil, "", ErrClientClosed
	}
	if existing := m.clients[key]; existing != nil && !existing.Closed() {
		m.mu.Unlock()
		_ = client.Close()
		return existing, resolved.root, nil
	}
	m.clients[key] = client
	m.mu.Unlock()
	return client, resolved.root, nil
}

// Diagnostics returns the language server diagnostics for one file.
func (m *Manager) Diagnostics(ctx context.Context, path string) ([]Diagnostic, error) {
	client, _, err := m.client(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return client.Diagnostics(ctx, path)
}

// Definition returns definition locations at a 1-based line/column.
func (m *Manager) Definition(ctx context.Context, path string, line, column int) ([]Location, error) {
	client, _, err := m.client(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return client.Definition(ctx, path, line, column)
}

// References returns reference locations at a 1-based line/column.
func (m *Manager) References(ctx context.Context, path string, line, column int, includeDeclaration bool) ([]Location, error) {
	client, _, err := m.client(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return client.References(ctx, path, line, column, includeDeclaration)
}

// Hover returns hover text at a 1-based line/column.
func (m *Manager) Hover(ctx context.Context, path string, line, column int) (string, error) {
	client, _, err := m.client(ctx, path, false)
	if err != nil {
		return "", err
	}
	return client.Hover(ctx, path, line, column)
}

// DocumentSymbols returns symbols for one file.
func (m *Manager) DocumentSymbols(ctx context.Context, path string) ([]Symbol, error) {
	client, _, err := m.client(ctx, path, false)
	if err != nil {
		return nil, err
	}
	return client.DocumentSymbols(ctx, path)
}

// AutoDiagnose runs diagnostics after file-writing tools touch code. It only
// engages for files inside a recognized project root and only when a language
// server executable is installed. Unavailable servers and timeouts are silent
// so writes never fail because of LSP; real diagnostics are returned as a
// compact block for the tool result.
func (m *Manager) AutoDiagnose(ctx context.Context, cwd string, paths []string) string {
	if len(paths) == 0 || os.Getenv("SAN_DISABLE_LSP") == "1" {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := 4 * time.Second
	if raw := strings.TrimSpace(os.Getenv("SAN_LSP_TIMEOUT_MS")); raw != "" {
		if ms, err := time.ParseDuration(raw + "ms"); err == nil && ms > 0 && ms <= 30*time.Second {
			timeout = ms
		}
	}
	diagCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	seen := make(map[string]bool, len(paths))
	var all []Diagnostic
	for _, path := range paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		if seen[abs] {
			continue
		}
		seen[abs] = true
		client, _, err := m.client(diagCtx, abs, true)
		if err != nil {
			continue
		}
		diags, err := client.Diagnostics(diagCtx, abs)
		if err != nil {
			continue
		}
		all = append(all, diags...)
	}
	if len(all) == 0 {
		return ""
	}
	base := cwd
	if base == "" {
		base, _ = os.Getwd()
	}
	return FormatDiagnostics(all, base)
}

// Close terminates every language server owned by the manager.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	clients := make([]*Client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.clients = make(map[string]*Client)
	m.mu.Unlock()
	for _, c := range clients {
		_ = c.Close()
	}
	return nil
}

func relPath(base, target string) (string, error) {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// FormatLocations renders locations for the LSP tool.
func FormatLocations(locs []Location, base string) string {
	if len(locs) == 0 {
		return "No locations found."
	}
	sort.SliceStable(locs, func(i, j int) bool {
		if locs[i].Path != locs[j].Path {
			return locs[i].Path < locs[j].Path
		}
		if locs[i].Line != locs[j].Line {
			return locs[i].Line < locs[j].Line
		}
		return locs[i].Column < locs[j].Column
	})
	var b strings.Builder
	seen := make(map[string]bool)
	for _, loc := range locs {
		path := loc.Path
		if base != "" {
			if rel, err := relPath(base, loc.Path); err == nil && rel != "" {
				path = rel
			}
		}
		key := fmt.Sprintf("%s:%d:%d", path, loc.Line, loc.Column)
		if seen[key] {
			continue
		}
		seen[key] = true
		fmt.Fprintf(&b, "%s:%d:%d\n", path, loc.Line, loc.Column)
	}
	return strings.TrimRight(b.String(), "\n")
}

// FormatSymbols renders a document symbol tree.
func FormatSymbols(symbols []Symbol, depth int) string {
	var b strings.Builder
	for _, sym := range symbols {
		indent := strings.Repeat("  ", depth)
		line := sym.Line
		if line <= 0 {
			line = 1
		}
		fmt.Fprintf(&b, "%s%s %s:%d", indent, sym.Kind, sym.Name, line)
		if sym.Detail != "" {
			fmt.Fprintf(&b, " — %s", sym.Detail)
		}
		b.WriteByte('\n')
		if len(sym.Children) > 0 {
			b.WriteString(FormatSymbols(sym.Children, depth+1))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
