package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// DefaultHealthTimeout bounds a marketplace health probe: long enough for a
// cold npx/uvx start, short enough that the card never looks stuck.
const DefaultHealthTimeout = 5 * time.Second

// HealthResult is the outcome of probing one MCP server.
type HealthResult struct {
	OK        bool          `json:"ok"`
	ToolCount int           `json:"toolCount"`
	Latency   time.Duration `json:"latency"`
	Err       string        `json:"err,omitempty"`
}

// CheckHealth starts cfg, performs the MCP initialize handshake and tools/list,
// and tears the connection down again. It goes through Client, so the probe
// speaks exactly the protocol a real connection does instead of a second,
// thinner implementation that could disagree with it.
//
// It always returns: the probe is bounded by timeout (DefaultHealthTimeout when
// timeout <= 0), and the transport's teardown is bounded by the SDK (stdin
// close, then SIGTERM, then SIGKILL), so a server that never answers cannot
// hold the caller open. The child process is stopped on every path, including
// timeout and handshake error.
func CheckHealth(ctx context.Context, cfg ServerConfig, timeout time.Duration) HealthResult {
	if timeout <= 0 {
		timeout = DefaultHealthTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	client := NewClient(cfg)
	err := client.Connect(probeCtx)
	result := HealthResult{Latency: time.Since(start)}
	if err != nil {
		result.Err = healthError(probeCtx, err, timeout)
	} else {
		result.OK = true
		result.ToolCount = len(client.CachedTools())
	}
	// Connect already closes a session that failed mid-handshake; on success
	// this is what stops the child process. It is a no-op when nothing is left.
	_ = client.Disconnect()
	return result
}

// healthError prefers the probe's own deadline over the transport error text,
// which otherwise buries "you waited too long" under a read-loop message.
func healthError(ctx context.Context, err error, timeout time.Duration) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("timed out after %s", timeout)
	case errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return err.Error()
	}
}
