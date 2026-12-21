package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The fake MCP server these tests probe is this test binary itself, re-exec'd
// with the variables below: a real stdio child that speaks just enough of the
// protocol for a health probe. Testing against a real process (rather than a
// stubbed dial) is the point here: the cleanup guarantee is about the child.
const (
	healthHelperEnv  = "SAN_MCP_HEALTH_HELPER"
	healthHelperMode = "SAN_MCP_HEALTH_HELPER_MODE"
	healthHelperPID  = "SAN_MCP_HEALTH_HELPER_PID"
	healthHelperExit = "SAN_MCP_HEALTH_HELPER_EXIT"
)

// TestHealthHelperProcess is the fake server when re-exec'd, and an ordinary
// no-op test otherwise. os.Exit keeps the testing package from writing "PASS"
// to the same stdout the MCP protocol runs over.
func TestHealthHelperProcess(t *testing.T) {
	if os.Getenv(healthHelperEnv) != "1" {
		return
	}
	if path := os.Getenv(healthHelperPID); path != "" {
		_ = os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	os.Exit(runHealthHelper(os.Getenv(healthHelperMode), os.Stdin, os.Stdout))
}

// runHealthHelper answers initialize, tools/list and the two optional listings
// over newline-delimited JSON-RPC. "hang" reads but never answers (the timeout
// path); "reject" refuses the handshake (the protocol-error path). It returns
// when stdin closes, which is how a probe's teardown reaches the child.
func runHealthHelper(mode string, in io.Reader, out io.Writer) int {
	defer func() {
		if path := os.Getenv(healthHelperExit); path != "" {
			_ = os.WriteFile(path, []byte("exited"), 0o600)
		}
	}()
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if len(msg.ID) == 0 || mode == "hang" {
			continue // a notification, or a server that never answers
		}
		var result any
		switch msg.Method {
		case "initialize":
			if mode == "reject" {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "helper rejects the handshake"}})
				continue
			}
			result = map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake-health-server", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{"name": "echo", "description": "Echo text", "inputSchema": map[string]any{"type": "object"}},
				{"name": "add", "description": "Add numbers", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "resources/list":
			result = map[string]any{"resources": []any{}}
		case "prompts/list":
			result = map[string]any{"prompts": []any{}}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "method not found: " + msg.Method}})
			continue
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}); err != nil {
			return 1
		}
	}
	return 0
}

// healthHelperConfig points a ServerConfig at the fake server in one mode,
// returning the pid and exit marker paths the helper writes.
func healthHelperConfig(t *testing.T, mode string) (cfg ServerConfig, pidFile, exitFile string) {
	t.Helper()
	dir := t.TempDir()
	pidFile = filepath.Join(dir, "pid")
	exitFile = filepath.Join(dir, "exit")
	return ServerConfig{
		Name:    "fake-" + mode,
		Type:    TransportSTDIO,
		Command: os.Args[0],
		Args:    []string{"-test.run=TestHealthHelperProcess"},
		Env: map[string]string{
			healthHelperEnv:  "1",
			healthHelperMode: mode,
			healthHelperPID:  pidFile,
			healthHelperExit: exitFile,
		},
	}, pidFile, exitFile
}

// waitForHealthHelperExit proves the child was stopped and reaped, not left
// running: the helper writes the marker on its way out.
func waitForHealthHelperExit(t *testing.T, exitFile string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(exitFile); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fake MCP server was not cleaned up: no exit marker at %s", exitFile)
}

func TestCheckHealthSuccess(t *testing.T) {
	cfg, pidFile, exitFile := healthHelperConfig(t, "ok")
	result := CheckHealth(context.Background(), cfg, 10*time.Second)
	if !result.OK {
		t.Fatalf("CheckHealth() not OK: %+v", result)
	}
	if result.ToolCount != 2 {
		t.Errorf("ToolCount = %d, want 2", result.ToolCount)
	}
	if result.Latency <= 0 {
		t.Errorf("Latency = %v, want > 0", result.Latency)
	}
	if result.Err != "" {
		t.Errorf("Err = %q, want empty", result.Err)
	}
	if _, err := os.Stat(pidFile); err != nil {
		t.Errorf("fake server never started: %v", err)
	}
	waitForHealthHelperExit(t, exitFile)
}

func TestCheckHealthBadCommand(t *testing.T) {
	cfg := ServerConfig{
		Name:    "missing",
		Type:    TransportSTDIO,
		Command: filepath.Join(t.TempDir(), "definitely-not-an-mcp-server"),
	}
	start := time.Now()
	result := CheckHealth(context.Background(), cfg, 2*time.Second)
	if result.OK {
		t.Fatalf("CheckHealth() OK for a missing command: %+v", result)
	}
	if result.Err == "" {
		t.Error("Err is empty; the failure reason was lost")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("CheckHealth took %v for a missing command; it should fail fast", elapsed)
	}
}

func TestCheckHealthTimeoutIsBoundedAndCleansUp(t *testing.T) {
	cfg, pidFile, exitFile := healthHelperConfig(t, "hang")
	const timeout = 300 * time.Millisecond
	start := time.Now()
	result := CheckHealth(context.Background(), cfg, timeout)
	elapsed := time.Since(start)
	if result.OK {
		t.Fatalf("CheckHealth() OK for a server that never answers: %+v", result)
	}
	if !strings.Contains(result.Err, "timed out") {
		t.Errorf("Err = %q, want it to say the probe timed out", result.Err)
	}
	// The probe is bounded by the timeout plus the SDK's own bounded process
	// teardown; it must not wait for the server to volunteer an answer.
	if elapsed > 3*time.Second {
		t.Errorf("CheckHealth took %v with a %v timeout; it is not bounded", elapsed, timeout)
	}
	if _, err := os.Stat(pidFile); err != nil {
		t.Errorf("fake server never started: %v", err)
	}
	waitForHealthHelperExit(t, exitFile)
}

func TestCheckHealthHandshakeErrorCleansUp(t *testing.T) {
	cfg, _, exitFile := healthHelperConfig(t, "reject")
	start := time.Now()
	result := CheckHealth(context.Background(), cfg, 5*time.Second)
	if result.OK {
		t.Fatalf("CheckHealth() OK for a server rejecting the handshake: %+v", result)
	}
	if result.Err == "" {
		t.Error("Err is empty; the handshake failure was lost")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("CheckHealth took %v after a rejected handshake", elapsed)
	}
	waitForHealthHelperExit(t, exitFile)
}
