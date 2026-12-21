package entry

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/remote"
)

// serveControlSender is the pairing host surface the serve console uses to
// answer approvals and forward prompts.
type serveControlSender interface {
	BroadcastPermissionResponse(remote.PermissionResponse) int
	SendPromptSubmit(string) (string, error)
}

// servePendingPermission is one approval waiting on the serve console.
type servePendingPermission struct {
	ID      string
	Expires int64 // unix milliseconds; 0 = no expiry
}

type serveInputKind int

const (
	serveInputIgnore serveInputKind = iota
	serveInputPermission
	serveInputPrompt
)

// serveInputAction is what one typed line asks the console to do.
type serveInputAction struct {
	Kind     serveInputKind
	Target   string // permission ID
	Decision string // remote.PermissionAllow or remote.PermissionDeny
	Always   bool   // ask for a session-scoped allow
	Text     string // prompt text
}

// parseServeInput classifies a console line. A bare y/n/a answers the oldest
// pending approval; y/n/a followed by an ID, ID prefix, or 1-based index
// answers that one. Anything else is a prompt. A decision word with extra text
// that does not identify a pending approval stays a prompt so typed text is
// never dropped.
func parseServeInput(line string, pending []servePendingPermission) serveInputAction {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return serveInputAction{}
	}
	fields := strings.Fields(trimmed)
	var decision string
	var always bool
	switch strings.ToLower(fields[0]) {
	case "y", "yes", "allow":
		decision = remote.PermissionAllow
	case "n", "no", "deny", "reject":
		decision = remote.PermissionDeny
	case "a", "always":
		decision = remote.PermissionAllow
		always = true
	default:
		return serveInputAction{Kind: serveInputPrompt, Text: trimmed}
	}
	target, ok := matchPendingPermission(strings.TrimSpace(strings.Join(fields[1:], " ")), pending)
	if !ok {
		if len(fields) > 1 {
			return serveInputAction{Kind: serveInputPrompt, Text: trimmed}
		}
		return serveInputAction{}
	}
	return serveInputAction{Kind: serveInputPermission, Target: target, Decision: decision, Always: always}
}

func matchPendingPermission(query string, pending []servePendingPermission) (string, bool) {
	if len(pending) == 0 {
		return "", false
	}
	if query == "" {
		return pending[0].ID, true
	}
	if idx, err := strconv.Atoi(query); err == nil {
		if idx >= 1 && idx <= len(pending) {
			return pending[idx-1].ID, true
		}
		return "", false
	}
	lower := strings.ToLower(query)
	for _, p := range pending {
		if strings.ToLower(p.ID) == lower {
			return p.ID, true
		}
	}
	match := ""
	for _, p := range pending {
		if strings.HasPrefix(strings.ToLower(p.ID), lower) {
			if match != "" {
				return "", false // ambiguous prefix
			}
			match = p.ID
		}
	}
	return match, match != ""
}

func formatArgsPreview(args map[string]any, limit int) string {
	if len(args) == 0 {
		return ""
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		var value string
		switch raw := args[key].(type) {
		case string:
			value = raw
		default:
			encoded, err := json.Marshal(raw)
			if err != nil {
				value = fmt.Sprint(raw)
			} else {
				value = string(encoded)
			}
		}
		value = strings.ReplaceAll(strings.ReplaceAll(value, "\n", " ⏎ "), "\r", "")
		if runes := []rune(value); limit > 0 && len(runes) > limit {
			value = string(runes[:limit]) + "…"
		}
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, " · ")
}

// serveConsole owns the serve terminal's approval and status output. It is
// safe for concurrent use by the pairing loop, control callbacks, and the
// stdin reader.
type serveConsole struct {
	out         io.Writer
	send        serveControlSender
	now         func() time.Time
	interactive bool

	mu      sync.Mutex
	pending []servePendingPermission
}

func newServeConsole(out io.Writer, send serveControlSender) *serveConsole {
	return &serveConsole{out: out, send: send, now: time.Now}
}

// setSender installs the host once it has started.
func (c *serveConsole) setSender(send serveControlSender) {
	c.mu.Lock()
	c.send = send
	c.mu.Unlock()
}

func (c *serveConsole) printf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.printfLocked(format, args...)
}

func (c *serveConsole) printfLocked(format string, args ...any) {
	if c.out == nil {
		return
	}
	fmt.Fprintf(c.out, format, args...)
}

func (c *serveConsole) nowLocked() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

func (c *serveConsole) pruneLocked() {
	now := c.nowLocked().UnixMilli()
	kept := c.pending[:0]
	for _, p := range c.pending {
		if p.Expires > 0 && now >= p.Expires {
			c.printfLocked("⌛ Approval %s expired without an answer.\n", p.ID)
			continue
		}
		kept = append(kept, p)
	}
	clear(c.pending[len(kept):])
	c.pending = kept
}

func (c *serveConsole) removeLocked(id string) bool {
	for i, p := range c.pending {
		if p.ID != id {
			continue
		}
		c.pending = append(c.pending[:i], c.pending[i+1:]...)
		return true
	}
	return false
}

// permissionRequested prints a pending approval from the agent-running computer.
func (c *serveConsole) permissionRequested(req remote.PermissionRequest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked()
	for _, p := range c.pending {
		if p.ID == req.ID {
			return
		}
	}
	c.pending = append(c.pending, servePendingPermission{ID: req.ID, Expires: req.Expires})
	index := len(c.pending)

	toolName := req.Tool
	if strings.TrimSpace(toolName) == "" {
		toolName = "tool"
	}
	c.printfLocked("\n⚠ Approval needed [%d] %s\n", index, toolName)
	if req.Summary != "" {
		c.printfLocked("  %s\n", req.Summary)
	}
	if args := formatArgsPreview(req.Args, 80); args != "" {
		c.printfLocked("  args: %s\n", args)
	}
	c.printfLocked("  id: %s", req.ID)
	if req.Expires > 0 {
		remaining := time.Until(time.UnixMilli(req.Expires))
		if remaining < 0 {
			remaining = 0
		}
		c.printfLocked("  (expires in %s)", remaining.Round(time.Second))
	}
	c.printfLocked("\n")
	if c.interactive {
		c.printfLocked("  reply: y = allow once · n = deny · a = always allow this tool · or type a prompt\n")
		if len(c.pending) > 1 {
			c.printfLocked("  %d approvals pending; add an ID or number to y/n/a to pick one (for example: y 2).\n", len(c.pending))
		}
	} else {
		c.printfLocked("  resolve on the agent computer; this console is not interactive.\n")
	}
}

// permissionResolved clears an approval answered locally or withdrawn.
func (c *serveConsole) permissionResolved(res remote.PermissionResolved) {
	c.mu.Lock()
	removed := c.removeLocked(res.ID)
	c.mu.Unlock()
	if !removed {
		return
	}
	label := res.Decision
	if label == "" {
		label = "cleared"
	}
	c.printf("✓ Approval %s cleared (%s).\n", res.ID, label)
}

// turnStatus prints agent turn progress from the paired computer.
func (c *serveConsole) turnStatus(status remote.TurnStatus) {
	icon, label := "▶", "running"
	switch status.State {
	case remote.TurnDone:
		icon, label = "✓", "done"
	case remote.TurnFailed:
		icon, label = "✗", "failed"
	}
	summary := ""
	if status.Summary != "" {
		summary = ": " + status.Summary
	}
	c.printf("%s Turn %s%s\n", icon, label, summary)
}

// handleLine answers an approval or forwards a prompt typed on the console.
func (c *serveConsole) handleLine(line string) {
	c.mu.Lock()
	c.pruneLocked()
	pending := append([]servePendingPermission(nil), c.pending...)
	send := c.send
	c.mu.Unlock()

	action := parseServeInput(line, pending)
	switch action.Kind {
	case serveInputPermission:
		resp := remote.PermissionResponse{ID: action.Target, Decision: action.Decision}
		if action.Always {
			resp.Note = remote.PermissionNoteSession
		}
		if send == nil || send.BroadcastPermissionResponse(resp) == 0 {
			c.printf("No paired computer received the answer for %s; it is still pending.\n", action.Target)
			return
		}
		c.mu.Lock()
		removed := c.removeLocked(action.Target)
		c.mu.Unlock()
		if !removed {
			return // already cleared by a resolved update
		}
		c.printf("→ Answered %s (%s).\n", action.Target, decisionLabel(action.Decision, action.Always))
	case serveInputPrompt:
		if send == nil {
			c.printf("No paired computer is connected; prompt not sent.\n")
			return
		}
		computer, err := send.SendPromptSubmit(action.Text)
		if err != nil {
			c.printf("Prompt not sent: %v\n", err)
			return
		}
		c.printf("→ Sent prompt to %s: %s\n", computer, action.Text)
	}
}

func decisionLabel(decision string, always bool) string {
	if decision == remote.PermissionDeny {
		return "denied"
	}
	if always {
		return "allowed for session"
	}
	return "allowed once"
}

// readInput consumes console lines until EOF.
func (c *serveConsole) readInput(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		c.handleLine(scanner.Text())
	}
}

// stdinIsTerminal reports whether the serve process can read interactive
// console lines from stdin.
func stdinIsTerminal() bool {
	stat, err := os.Stdin.Stat()
	return err == nil && stat.Mode()&os.ModeCharDevice != 0
}
