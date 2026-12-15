package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("lsp: rpc error %d: %s", e.Code, e.Message)
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcResponse struct {
	Result json.RawMessage
	Error  *rpcError
}

type outgoingMessage struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rawPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type rawRange struct {
	Start rawPosition `json:"start"`
	End   rawPosition `json:"end"`
}

type rawLocation struct {
	URI                  string    `json:"uri"`
	Range                *rawRange `json:"range"`
	TargetURI            string    `json:"targetUri"`
	TargetRange          *rawRange `json:"targetRange"`
	TargetSelectionRange *rawRange `json:"targetSelectionRange"`
}

type rawDiagnostic struct {
	Range    rawRange        `json:"range"`
	Severity int             `json:"severity"`
	Code     any             `json:"code"`
	Source   string          `json:"source"`
	Message  string          `json:"message"`
	Related  json.RawMessage `json:"relatedInformation"`
}

type publishDiagnosticsParams struct {
	URI         string          `json:"uri"`
	Version     *int            `json:"version"`
	Diagnostics []rawDiagnostic `json:"diagnostics"`
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = 8192
	}
	if b.buf.Len() < b.max {
		remain := b.max - b.buf.Len()
		if len(p) > remain {
			b.buf.Write(p[:remain])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Client is one running language server process speaking JSON-RPC over stdio.
type Client struct {
	cfg     ServerConfig
	root    string
	rootURI string

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr cappedBuffer

	writeMu sync.Mutex

	mu          sync.Mutex
	pending     map[int64]chan rpcResponse
	nextID      int64
	versions    map[string]int
	diagnostics map[string][]Diagnostic
	diagWaiters map[string][]chan []Diagnostic

	closed    chan struct{}
	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error
}

func startClient(ctx context.Context, cfg ServerConfig, root string) (*Client, error) {
	if cfg.Command == "" {
		return nil, ErrServerUnavailable
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = absRoot
	cmd.Env = os.Environ()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: stdout pipe: %w", err)
	}
	c := &Client{
		cfg:         cfg,
		root:        absRoot,
		rootURI:     pathToURI(absRoot),
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		pending:     make(map[int64]chan rpcResponse),
		versions:    make(map[string]int),
		diagnostics: make(map[string][]Diagnostic),
		diagWaiters: make(map[string][]chan []Diagnostic),
		closed:      make(chan struct{}),
	}
	cmd.Stderr = &c.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("lsp: start %s: %w", cfg.Command, err)
	}
	go c.readLoop()

	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := c.initialize(initCtx); err != nil {
		_ = c.Close()
		if detail := strings.TrimSpace(c.stderr.String()); detail != "" {
			return nil, fmt.Errorf("%w: %s", err, firstLine(detail))
		}
		return nil, err
	}
	return c, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func (c *Client) initialize(ctx context.Context) error {
	params := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   c.rootURI,
		"workspaceFolders": []map[string]string{{
			"uri":  c.rootURI,
			"name": filepath.Base(c.root),
		}},
		"capabilities": map[string]any{
			"workspace": map[string]any{
				"workspaceFolders": true,
				"configuration":    true,
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{"dynamicRegistration": false},
				"publishDiagnostics": map[string]any{
					"relatedInformation": true,
					"versionSupport":     true,
				},
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition":     map[string]any{"linkSupport": false},
				"references":     map[string]any{},
				"documentSymbol": map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
	}
	var result json.RawMessage
	if err := c.request(ctx, "initialize", params, &result); err != nil {
		return err
	}
	return c.notify("initialized", map[string]any{})
}

func (c *Client) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *Client) closeSignal() {
	c.closeOnce.Do(func() { close(c.closed) })
	c.mu.Lock()
	pending := c.pending
	c.pending = make(map[int64]chan rpcResponse)
	waiters := c.diagWaiters
	c.diagWaiters = make(map[string][]chan []Diagnostic)
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcResponse{Error: &rpcError{Code: -32000, Message: ErrClientClosed.Error()}}:
		default:
		}
	}
	for _, list := range waiters {
		for _, ch := range list {
			select {
			case ch <- nil:
			default:
			}
		}
	}
}

func (c *Client) readLoop() {
	defer c.closeSignal()
	reader := bufio.NewReaderSize(c.stdout, 64*1024)
	for {
		payload, err := readFrame(reader)
		if err != nil {
			return
		}
		var env rpcEnvelope
		if err := json.Unmarshal(payload, &env); err != nil {
			continue
		}
		switch {
		case env.Method != "" && len(env.ID) > 0 && string(env.ID) != "null":
			c.respondToServerRequest(env)
		case env.Method != "":
			c.handleNotification(env)
		case len(env.ID) > 0:
			c.handleResponse(env)
		}
	}
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if key, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 || n > 64<<20 {
				return nil, fmt.Errorf("lsp: invalid Content-Length")
			}
			contentLength = n
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("lsp: missing Content-Length")
	}
	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func (c *Client) respondToServerRequest(env rpcEnvelope) {
	var result any
	if env.Method == "workspace/configuration" {
		var items []any
		if json.Unmarshal(env.Params, &items) == nil {
			result = make([]any, len(items))
		} else {
			result = []any{}
		}
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(env.ID),
		"result":  result,
	}
	c.writeJSON(resp)
}

func parseMessageID(raw json.RawMessage) (int64, bool) {
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		n, err := strconv.ParseInt(s, 10, 64)
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

func (c *Client) handleResponse(env rpcEnvelope) {
	id, ok := parseMessageID(env.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- rpcResponse{Result: env.Result, Error: env.Error}:
	default:
	}
}

func (c *Client) handleNotification(env rpcEnvelope) {
	switch env.Method {
	case "textDocument/publishDiagnostics":
		var params publishDiagnosticsParams
		if err := json.Unmarshal(env.Params, &params); err != nil {
			return
		}
		path := pathFromURI(params.URI)
		if path == "" {
			return
		}
		diags := make([]Diagnostic, 0, len(params.Diagnostics))
		for _, raw := range params.Diagnostics {
			diags = append(diags, convertDiagnostic(path, raw))
		}
		c.mu.Lock()
		c.diagnostics[params.URI] = diags
		waiters := c.diagWaiters[params.URI]
		delete(c.diagWaiters, params.URI)
		c.mu.Unlock()
		for _, ch := range waiters {
			select {
			case ch <- diags:
			default:
			}
		}
	}
}

func convertDiagnostic(path string, raw rawDiagnostic) Diagnostic {
	code := ""
	switch v := raw.Code.(type) {
	case string:
		code = v
	case float64:
		code = strconv.FormatInt(int64(v), 10)
	}
	return Diagnostic{
		Path:      path,
		Line:      raw.Range.Start.Line + 1,
		Column:    raw.Range.Start.Character + 1,
		EndLine:   raw.Range.End.Line + 1,
		EndColumn: raw.Range.End.Character + 1,
		Severity:  raw.Severity,
		Message:   raw.Message,
		Source:    raw.Source,
		Code:      code,
	}
}

func (c *Client) writeJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return ErrClientClosed
	}
	if _, err := fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
		return err
	}
	_, err = c.stdin.Write(payload)
	return err
}

func (c *Client) notify(method string, params any) error {
	return c.writeJSON(outgoingMessage{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *Client) request(ctx context.Context, method string, params any, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := atomic.AddInt64(&c.nextID, 1)
	respCh := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.isClosed() {
		c.mu.Unlock()
		return ErrClientClosed
	}
	c.pending[id] = respCh
	c.mu.Unlock()
	if err := c.writeJSON(outgoingMessage{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.closed:
		return ErrClientClosed
	case resp := <-respCh:
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return fmt.Errorf("lsp: decode %s result: %w", method, err)
			}
		}
		return nil
	}
}

// Close sends shutdown/exit and terminates the language server process.
func (c *Client) Close() error {
	if c.isClosed() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	_ = c.request(ctx, "shutdown", nil, nil)
	cancel()
	_ = c.notify("exit", nil)
	_ = c.stdin.Close()
	c.closeSignal()
	done := make(chan struct{})
	go func() {
		c.waitOnce.Do(func() { c.waitErr = c.cmd.Wait() })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-done
	}
	return nil
}

func pathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	abs = filepath.Clean(abs)
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	if runtime.GOOS == "windows" {
		u.Path = "/" + strings.TrimPrefix(u.Path, "/")
	}
	return u.String()
}

func pathFromURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
		if strings.HasPrefix(path, "/") {
			path = path[1:]
		}
		path = strings.ReplaceAll(path, "/", `\`)
	}
	path = filepath.FromSlash(path)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

func languageIDForPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".ts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".java":
		return "java"
	case ".rb":
		return "ruby"
	case ".json", ".jsonc":
		return "json"
	case ".md":
		return "markdown"
	default:
		return "plaintext"
	}
}

func (c *Client) documentURI(path string) (string, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	abs = filepath.Clean(abs)
	return abs, pathToURI(abs), nil
}

func (c *Client) syncDocument(path string) (string, string, error) {
	abs, uri, err := c.documentURI(path)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", "", err
	}
	c.mu.Lock()
	version := c.versions[uri]
	opened := version > 0
	if opened {
		version++
	} else {
		version = 1
	}
	c.versions[uri] = version
	c.mu.Unlock()
	languageID := languageIDForPath(abs)
	if c.cfg.LanguageID != "" {
		languageID = c.cfg.LanguageID
	}
	var sendErr error
	if opened {
		sendErr = c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []map[string]any{{"text": string(data)}},
		})
	} else {
		sendErr = c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": languageID,
				"version":    version,
				"text":       string(data),
			},
		})
	}
	return abs, uri, sendErr
}

// Diagnostics opens or updates path, waits for the next publishDiagnostics
// notification for it, and returns the reported problems.
func (c *Client) Diagnostics(ctx context.Context, path string) ([]Diagnostic, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	abs, uri, err := c.documentURI(path)
	if err != nil {
		return nil, err
	}
	waitCh := make(chan []Diagnostic, 1)
	c.mu.Lock()
	c.diagnostics[uri] = nil
	c.diagWaiters[uri] = append(c.diagWaiters[uri], waitCh)
	c.mu.Unlock()
	removeWaiter := func() {
		c.mu.Lock()
		list := c.diagWaiters[uri]
		for i, ch := range list {
			if ch == waitCh {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(c.diagWaiters, uri)
		} else {
			c.diagWaiters[uri] = list
		}
		c.mu.Unlock()
	}
	if _, _, err := c.syncDocument(abs); err != nil {
		removeWaiter()
		return nil, err
	}
	select {
	case <-ctx.Done():
		removeWaiter()
		return nil, ctx.Err()
	case <-c.closed:
		removeWaiter()
		return nil, ErrClientClosed
	case diags := <-waitCh:
		if diags == nil {
			return nil, ErrClientClosed
		}
		return diags, nil
	}
}

func positionParams(uri string, line, column int) map[string]any {
	line0 := line - 1
	if line0 < 0 {
		line0 = 0
	}
	col0 := column - 1
	if col0 < 0 {
		col0 = 0
	}
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line0, "character": col0},
	}
}

// Definition resolves the definition(s) at a 1-based line/column.
func (c *Client) Definition(ctx context.Context, path string, line, column int) ([]Location, error) {
	_, uri, err := c.syncDocument(path)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.request(ctx, "textDocument/definition", positionParams(uri, line, column), &raw); err != nil {
		return nil, err
	}
	return decodeLocations(raw), nil
}

// References returns references to the symbol at a 1-based line/column.
func (c *Client) References(ctx context.Context, path string, line, column int, includeDeclaration bool) ([]Location, error) {
	_, uri, err := c.syncDocument(path)
	if err != nil {
		return nil, err
	}
	params := positionParams(uri, line, column)
	params["context"] = map[string]any{"includeDeclaration": includeDeclaration}
	var raw json.RawMessage
	if err := c.request(ctx, "textDocument/references", params, &raw); err != nil {
		return nil, err
	}
	return decodeLocations(raw), nil
}

func decodeLocations(raw json.RawMessage) []Location {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		items = []json.RawMessage{trimmed}
	}
	out := make([]Location, 0, len(items))
	for _, item := range items {
		var loc rawLocation
		if err := json.Unmarshal(item, &loc); err != nil {
			continue
		}
		uri := loc.URI
		if uri == "" {
			uri = loc.TargetURI
		}
		r := loc.Range
		if loc.TargetSelectionRange != nil {
			r = loc.TargetSelectionRange
		} else if loc.TargetRange != nil {
			r = loc.TargetRange
		}
		if uri == "" || r == nil {
			continue
		}
		path := pathFromURI(uri)
		if path == "" {
			continue
		}
		out = append(out, Location{
			Path:      path,
			Line:      r.Start.Line + 1,
			Column:    r.Start.Character + 1,
			EndLine:   r.End.Line + 1,
			EndColumn: r.End.Character + 1,
		})
	}
	return out
}

// Hover returns hover text at a 1-based line/column.
func (c *Client) Hover(ctx context.Context, path string, line, column int) (string, error) {
	_, uri, err := c.syncDocument(path)
	if err != nil {
		return "", err
	}
	var result struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := c.request(ctx, "textDocument/hover", positionParams(uri, line, column), &result); err != nil {
		return "", err
	}
	return decodeHoverContents(result.Contents), nil
}

func decodeHoverContents(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var obj struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	if json.Unmarshal(trimmed, &obj) == nil && obj.Value != "" {
		return obj.Value
	}
	var arr []json.RawMessage
	if json.Unmarshal(trimmed, &arr) == nil {
		var parts []string
		for _, item := range arr {
			if text := decodeHoverContents(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// DocumentSymbols returns symbols in path.
func (c *Client) DocumentSymbols(ctx context.Context, path string) ([]Symbol, error) {
	_, uri, err := c.syncDocument(path)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.request(ctx, "textDocument/documentSymbol", map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}, &raw); err != nil {
		return nil, err
	}
	return decodeSymbols(raw), nil
}

func decodeSymbols(raw json.RawMessage) []Symbol {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var items []struct {
		Name           string          `json:"name"`
		Detail         string          `json:"detail"`
		Kind           int             `json:"kind"`
		Range          *rawRange       `json:"range"`
		SelectionRange *rawRange       `json:"selectionRange"`
		Location       *rawLocation    `json:"location"`
		Children       json.RawMessage `json:"children"`
	}
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil
	}
	out := make([]Symbol, 0, len(items))
	for _, item := range items {
		r := item.SelectionRange
		if r == nil {
			r = item.Range
		}
		if r == nil && item.Location != nil {
			r = item.Location.Range
		}
		sym := Symbol{
			Name:   item.Name,
			Detail: item.Detail,
			Kind:   symbolKindName(item.Kind),
		}
		if r != nil {
			sym.Line = r.Start.Line + 1
			sym.Column = r.Start.Character + 1
			sym.EndLine = r.End.Line + 1
			sym.EndColumn = r.End.Character + 1
		}
		if len(item.Children) > 0 {
			sym.Children = decodeSymbols(item.Children)
		}
		out = append(out, sym)
	}
	return out
}

func symbolKindName(kind int) string {
	names := map[int]string{
		1: "File", 2: "Module", 3: "Namespace", 4: "Package", 5: "Class", 6: "Method",
		7: "Property", 8: "Field", 9: "Constructor", 10: "Enum", 11: "Interface",
		12: "Function", 13: "Variable", 14: "Constant", 15: "String", 16: "Number",
		17: "Boolean", 18: "Array", 19: "Object", 20: "Key", 21: "Null", 22: "EnumMember",
		23: "Struct", 24: "Event", 25: "Operator", 26: "TypeParameter",
	}
	if name, ok := names[kind]; ok {
		return name
	}
	return "Symbol"
}

// Closed reports whether the server process has stopped.
func (c *Client) Closed() bool { return c.isClosed() }
