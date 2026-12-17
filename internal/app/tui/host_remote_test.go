package tui

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/tui-go/term"
)

func schemaHasComputerParam(t *testing.T) map[string]bool {
	t.Helper()
	out := make(map[string]bool)
	for _, schema := range tool.GetToolSchemasWith(tool.SchemaOptions{}) {
		def, ok := schema.Definition.(map[string]any)
		if !ok {
			continue
		}
		props, _ := def["properties"].(map[string]any)
		_, present := props["computer"]
		out[schema.Name] = present
	}
	return out
}

func TestPairCardCreateCodeAndInactiveRemoteSchema(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 120, 40)
	h.remoteHostPort = -1
	h.remoteStunServers = []string{}

	t.Setenv("HOME", t.TempDir())
	t.Cleanup(func() { tool.SetRemoteRouter(nil) })

	if tool.HasRemoteComputers() {
		t.Fatal("fresh host should have no remote computers")
	}
	for name, present := range schemaHasComputerParam(t) {
		if present {
			t.Fatalf("%s schema exposed computer before any paired computer connected", name)
		}
	}

	h.Submit("/pair")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"Pair Computers", "Enter pairing code", "Host: create pairing code", "Google STUN", "XXXXXX-XX"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("pair card missing %q:\n%s", want, screen)
		}
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEscape})
	h.Engine().RenderNow()
	if h.activeRemotePanel != nil {
		t.Fatal("Esc did not dismiss the pair card")
	}

	h.Submit("/pair create testhost")
	h.Engine().RenderNow()
	if h.remoteHost == nil {
		t.Fatal("pair create did not start the host")
	}
	offers := h.remoteHost.Pairings()
	if len(offers) != 1 {
		t.Fatalf("pairing offers = %+v, want 1", offers)
	}
	code := offers[0].Code
	if !regexp.MustCompile(`^[A-Z0-9]{6}-[A-Z0-9]{2}$`).MatchString(code) {
		t.Fatalf("pairing code = %q, want XXXXXX-XX", code)
	}
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, code) || !strings.Contains(screen, "XXXXXX-XX") {
		t.Fatalf("pair card missing generated code %q:\n%s", code, screen)
	}
	// A generated code alone does not activate remote tool parameters.
	for name, present := range schemaHasComputerParam(t) {
		if present {
			t.Fatalf("%s schema exposed computer with no connected computer", name)
		}
	}

	h.Submit("/pair cancel " + code)
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Cancelled pairing code "+code) {
		t.Fatalf("cancel notice missing:\n%s", screen)
	}
	if got := len(h.remoteHost.Pairings()); got != 0 {
		t.Fatalf("offers after cancel = %d, want 0", got)
	}

	h.Submit("/pair join nope")
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "not valid") {
		t.Fatalf("invalid code notice missing:\n%s", screen)
	}

	// Leave the host around so a second test can reuse the same subcommands
	// without binding the default port; cleanup closes it.
	h.dismissOverlay()
}

func TestPairJoinConnectsAndActivatesRemoteToolSchema(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 120, 40)
	h.remoteHostPort = -1
	h.remoteStunServers = []string{}
	t.Cleanup(func() { tool.SetRemoteRouter(nil) })

	h.Submit("/pair create pairhost")
	h.Engine().RenderNow()
	if h.remoteHost == nil {
		t.Fatal("pair create did not start host")
	}
	offers := h.remoteHost.Pairings()
	if len(offers) != 1 {
		t.Fatalf("offers = %+v", offers)
	}
	code := offers[0].Code
	// Direct loopback signaling URL avoids depending on UDP broadcast discovery
	// or firewall rules for the LAN interface in CI.
	u, err := url.Parse(h.remoteHost.URL())
	if err != nil {
		t.Fatalf("parse host URL: %v", err)
	}
	u.Host = net.JoinHostPort("127.0.0.1", u.Port())
	pairingInput := u.String() + "#" + code
	h.Submit("/pair join " + pairingInput)

	deadline := time.Now().Add(8 * time.Second)
	for {
		if h.remoteAgent != nil && h.remoteAgent.Status().Connected && tool.HasRemoteComputers() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pair join did not connect: status=%+v computers=%+v screen=%s", h.remoteAgentStatusForTest(), tool.RemoteComputers(), strings.Join(ht.ScreenLines(), "\n"))
		}
		time.Sleep(25 * time.Millisecond)
	}

	computers := tool.RemoteComputers()
	if len(computers) == 0 {
		t.Fatal("connected pairing exposed no remote computers")
	}
	computer := computers[0]
	if computer.Name == "" {
		t.Fatal("paired computer has no name")
	}
	params := schemaHasComputerParam(t)
	if !params[tool.ToolRead] || !params[tool.ToolBash] || !params[tool.ToolWrite] {
		t.Fatalf("remote computer parameter not activated: %v", params)
	}
	if params[tool.ToolAskUserQuestion] || params[tool.ToolCron] {
		t.Fatalf("session-local tools exposed remote computer parameter: %v", params)
	}

	// Exercise a real remote tool call through the paired router.
	t.Setenv("HOME", t.TempDir())
	router := tool.GetRemoteRouter()
	if router == nil {
		t.Fatal("remote router missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := router.RemoteCall(ctx, computer.Name, tool.ToolRead, map[string]any{"file_path": "/definitely/not/a/local/file"})
	if err != nil {
		t.Fatalf("remote Read call failed: %v", err)
	}
	// The call actually ran on the paired side; a missing file must produce a
	// structured tool error rather than a transport failure.
	if res.Success {
		t.Fatalf("unexpected success reading missing remote file: %+v", res)
	}

	h.Submit("/pair leave")
	h.Engine().RenderNow()
	if strings.Contains(strings.Join(ht.ScreenLines(), "\n"), "Left the remote pairing") == false {
		t.Fatalf("leave notice missing:\n%s", strings.Join(ht.ScreenLines(), "\n"))
	}
	if h.remoteAgent != nil {
		t.Fatal("remote agent still active after /pair leave")
	}
}

func (h *Host) remoteAgentStatusForTest() any {
	if h.remoteAgent == nil {
		return nil
	}
	return h.remoteAgent.Status()
}
