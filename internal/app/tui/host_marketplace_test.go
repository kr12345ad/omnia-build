package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/infra/secret"
	"github.com/genai-io/san/internal/mcp"
	"github.com/genai-io/tui-go/term"
)

func waitForMarketplaceText(t *testing.T, h *Host, ht *term.Headless, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var screen string
	for time.Now().Before(deadline) {
		h.Engine().RenderNow()
		screen = strings.Join(ht.ScreenLines(), "\n")
		if strings.Contains(screen, want) {
			return screen
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q on screen:\n%s", want, screen)
	return screen
}

func newMarketplaceTestHost(t *testing.T, width, height int) (*Host, *term.Headless) {
	t.Helper()
	mcp.ResetDefault()
	t.Cleanup(mcp.ResetDefault)
	h, ht := newTestHost(t, width, height)
	if err := mcp.Initialize(mcp.Options{CWD: h.cwd}); err != nil {
		t.Fatalf("mcp.Initialize: %v", err)
	}
	h.mcp = mcp.Default()
	return h, ht
}

func readMarketplaceMCPConfig(t *testing.T, home string) mcp.MCPConfig {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".san", "mcp.json"))
	if err != nil {
		t.Fatalf("read user mcp.json: %v", err)
	}
	var cfg mcp.MCPConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("decode user mcp.json: %v", err)
	}
	return cfg
}

func TestMarketplacePanelBrowseSearchTabsAndInfo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)
	h, ht := newMarketplaceTestHost(t, 120, 40)

	h.Submit("/marketplace")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"MCP Marketplace", "14,954 servers", "0xinsider", "ALL", "INSTALLED", "Enter install"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("marketplace panel missing %q:\n%s", want, screen)
		}
	}
	if h.activeMarketplacePanel == nil {
		t.Fatal("marketplace panel was not tracked as active")
	}

	// Tokenized search covers runtime labels and commands, not just names.
	h.activeMarketplacePanel.SetQuery("python")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "Python") || strings.Contains(screen, "0xinsider") {
		t.Fatalf("python runtime search did not filter rows:\n%s", screen)
	}
	if h.activeMarketplacePanel.Query() != "python" {
		t.Fatalf("Query() = %q, want python", h.activeMarketplacePanel.Query())
	}

	// Installed tab starts empty in a fresh HOME.
	h.activeMarketplacePanel.SetActiveTab(1)
	h.Engine().RenderNow()
	if h.activeMarketplacePanel.ActiveTab() != 1 {
		t.Fatalf("ActiveTab() = %d, want 1", h.activeMarketplacePanel.ActiveTab())
	}
	if screen = strings.Join(ht.ScreenLines(), "\n"); strings.Contains(screen, "0xinsider") {
		t.Fatalf("installed tab should not show uninstalled catalog rows:\n%s", screen)
	}
	h.activeMarketplacePanel.SetQuery("")
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEscape})
	h.Engine().RenderNow()
	if h.activeMarketplacePanel != nil {
		t.Fatal("Esc did not dismiss marketplace panel state")
	}

	// /marketplace <query> and /marketplace search <query> prefill the search.
	h.Submit("/marketplace search anki")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if h.activeMarketplacePanel == nil || h.activeMarketplacePanel.Query() != "anki" {
		t.Fatalf("search prefill missing:\n%s", screen)
	}
	if !strings.Contains(screen, "Anki MCP Server") || strings.Contains(screen, "0xinsider") {
		t.Fatalf("anki search results unexpected:\n%s", screen)
	}
	h.dismissOverlay()

	// /marketplace installed opens the Installed tab directly.
	h.Submit("/marketplace installed")
	h.Engine().RenderNow()
	if h.activeMarketplacePanel == nil || h.activeMarketplacePanel.ActiveTab() != 1 {
		t.Fatalf("installed command did not open Installed tab")
	}
	h.dismissOverlay()

	// Info lists catalog metadata and env vars.
	h.Submit("/marketplace info 0xinsider")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"0xinsider", "io.github.0xinsider/mcp", "npx -y @0xinsider/mcp", "OXINSIDER_API_KEY", "secret"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("info notice missing %q:\n%s", want, screen)
		}
	}
	h.Submit("/marketplace info does-not-exist-xyz")
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "MCP server not found") {
		t.Fatalf("missing info notice:\n%s", screen)
	}
	h.Submit("/marketplace help")
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "/marketplace install") || !strings.Contains(screen, "/marketplace installed") {
		t.Fatalf("marketplace usage missing:\n%s", screen)
	}
}

func TestMarketplaceSetupInstallConfigureAndRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)
	h, ht := newMarketplaceTestHost(t, 120, 40)

	connected := make(chan string, 4)
	h.mcpConnectFn = func(_ context.Context, name string) error {
		connected <- name
		return nil
	}

	// Open filtered catalog and press Enter on the first server (needs env setup).
	h.Submit("/marketplace 0xinsider")
	h.Engine().RenderNow()
	if h.activeMarketplacePanel == nil || h.activeMarketplacePanel.Query() != "0xinsider" {
		t.Fatal("marketplace search panel not open")
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"MCP Setup", "OXINSIDER_API_KEY", "Install 0xinsider", "not set"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("setup panel missing %q:\n%s", want, screen)
		}
	}

	// Move to the env var row, edit it through the masked prompt, then install.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyDown})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	if h.layout.PromptSlot == nil || !h.layout.PromptSlot.Active() {
		t.Fatal("env edit did not open docked prompt")
	}
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "0xinsider · OXINSIDER_API_KEY") {
		t.Fatalf("env prompt missing label:\n%s", screen)
	}
	h.Engine().DispatchEvent(term.PasteEvent{Text: "oxi_test_key"})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"MCP Setup", "Updated OXINSIDER_API_KEY", "set"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("setup panel after edit missing %q:\n%s", want, screen)
		}
	}

	// The action row is selected again after reopening; Enter installs.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	select {
	case name := <-connected:
		if name != "0xinsider-mcp" {
			t.Fatalf("connected server = %q, want 0xinsider-mcp", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("install did not trigger connection")
	}

	// Marketplace reopens with the previous query and status; config is saved.
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "MCP Marketplace") || !strings.Contains(screen, "Installed MCP server 0xinsider-mcp") {
		t.Fatalf("marketplace did not reopen with install status:\n%s", screen)
	}
	userCfg := readMarketplaceMCPConfig(t, home)
	saved, ok := userCfg.MCPServers["0xinsider-mcp"]
	if !ok {
		t.Fatalf("user mcp.json missing 0xinsider: %+v", userCfg.MCPServers)
	}
	if saved.Type != mcp.TransportSTDIO || saved.Command != "npx" || strings.Join(saved.Args, " ") != "-y @0xinsider/mcp" {
		t.Fatalf("saved config = %+v", saved)
	}
	if saved.Env["OXINSIDER_API_KEY"] != "oxi_test_key" {
		t.Fatalf("saved env = %#v", saved.Env)
	}

	h.dismissOverlay()
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Installed and connected MCP server 0xinsider-mcp") {
		t.Fatalf("install success notice missing:\n%s", screen)
	}

	// Configure the installed server's env from the Installed tab (Ctrl+E).
	connected = make(chan string, 4)
	h.mcpConnectFn = func(_ context.Context, name string) error {
		connected <- name
		return nil
	}
	h.Submit("/marketplace installed")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "0xinsider") || !strings.Contains(screen, "INSTALLED") {
		t.Fatalf("installed tab missing server:\n%s", screen)
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'e', Mod: term.ModCtrl})
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	for _, want := range []string{"MCP Setup", "Save 0xinsider", "OXINSIDER_API_KEY", "set"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("configure panel missing %q:\n%s", want, screen)
		}
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyDown})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	for range len("oxi_test_key") {
		h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyBackspace})
	}
	h.Engine().DispatchEvent(term.PasteEvent{Text: "oxi_new_key"})
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	// Action row is selected; save and reconnect.
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEnter})
	h.Engine().RenderNow()
	select {
	case name := <-connected:
		if name != "0xinsider-mcp" {
			t.Fatalf("reconnected server = %q, want 0xinsider-mcp", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("configure save did not trigger reconnect")
	}
	userCfg = readMarketplaceMCPConfig(t, home)
	if got := userCfg.MCPServers["0xinsider-mcp"].Env["OXINSIDER_API_KEY"]; got != "oxi_new_key" {
		t.Fatalf("updated env = %q, want oxi_new_key", got)
	}

	// Ctrl+D twice removes the installed server from the Installed tab.
	h.dismissOverlay()
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Updated and connected MCP server 0xinsider-mcp") {
		t.Fatalf("configure success notice missing:\n%s", screen)
	}
	h.Submit("/marketplace installed")
	h.Engine().RenderNow()
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'd', Mod: term.ModCtrl})
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Press Ctrl+D again") {
		t.Fatalf("uninstall confirmation missing:\n%s", screen)
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 'd', Mod: term.ModCtrl})
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Removed MCP server 0xinsider-mcp") {
		t.Fatalf("uninstall status missing:\n%s", screen)
	}
	if _, ok := h.mcp.Config("0xinsider-mcp"); ok {
		t.Fatal("server still configured after uninstall")
	}
}

func TestMarketplaceCommandInstallWithEnvAndRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)
	h, ht := newMarketplaceTestHost(t, 120, 40)

	connected := make(chan string, 8)
	h.mcpConnectFn = func(_ context.Context, name string) error {
		connected <- name
		return nil
	}

	h.Submit("/marketplace install 0xinsider OXINSIDER_API_KEY=cmd_key")
	h.Engine().RenderNow()
	select {
	case name := <-connected:
		if name != "0xinsider-mcp" {
			t.Fatalf("connected server = %q, want 0xinsider-mcp", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("command install did not connect")
	}
	waitForMarketplaceText(t, h, ht, "Installed and connected MCP server 0xinsider-mcp", 2*time.Second)
	userCfg := readMarketplaceMCPConfig(t, home)
	if got := userCfg.MCPServers["0xinsider-mcp"].Env["OXINSIDER_API_KEY"]; got != "cmd_key" {
		t.Fatalf("command env = %q, want cmd_key", got)
	}

	// Installing an already-installed server does not create a duplicate key.
	h.Submit("/marketplace install 0xinsider")
	select {
	case name := <-connected:
		if name != "0xinsider-mcp" {
			t.Fatalf("reconnect server = %q, want 0xinsider-mcp", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("existing install did not trigger connect")
	}
	if got := len(readMarketplaceMCPConfig(t, home).MCPServers); got != 1 {
		t.Fatalf("configured server count = %d, want 1", got)
	}

	h.Submit("/marketplace info 0xinsider")
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "installed as: 0xinsider-mcp") {
		t.Fatalf("info did not report installed server:\n%s", screen)
	}

	h.Submit("/marketplace remove 0xinsider")
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Removed MCP server 0xinsider-mcp") {
		t.Fatalf("remove status missing:\n%s", screen)
	}
	if _, ok := h.mcp.Config("0xinsider-mcp"); ok {
		t.Fatal("server still configured after command remove")
	}

	// Without env flags, a server that needs setup opens the setup overlay;
	// Esc cancels without installing.
	h.Submit("/marketplace install 0xinsider")
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "MCP Setup") {
		t.Fatalf("command install without env did not open setup:\n%s", screen)
	}
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyEscape})
	h.Engine().RenderNow()
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Cancelled MCP setup for 0xinsider") {
		t.Fatalf("cancel notice missing:\n%s", screen)
	}
	if _, ok := h.mcp.Config("0xinsider-mcp"); ok {
		t.Fatal("cancelled setup installed the server")
	}

	// A no-env server installs directly from the command.
	h.Submit("/marketplace install ai.ankimcp/anki-mcp-server")
	h.Engine().RenderNow()
	select {
	case name := <-connected:
		if name != "ankimcp-anki-mcp-server" {
			t.Fatalf("anki install key = %q", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("anki install did not connect")
	}
	if screen := strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "Installed and connected MCP server ankimcp-anki-mcp-server") {
		t.Fatalf("anki install notice missing:\n%s", screen)
	}
}

func TestMarketplaceHealthBadgeAndCtrlT(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)
	h, ht := newMarketplaceTestHost(t, 120, 40)

	if err := h.mcp.AddServer("health-srv", mcp.ServerConfig{
		Name: "health-srv", Type: mcp.TransportSTDIO, Command: "fake-health-server",
	}, mcp.ScopeUser); err != nil {
		t.Fatalf("AddServer: %v", err)
	}

	var probed string
	h.marketplaceHealthFn = func(_ context.Context, cfg mcp.ServerConfig, timeout time.Duration) mcp.HealthResult {
		probed = cfg.Name
		if timeout != mcp.DefaultHealthTimeout {
			t.Errorf("timeout = %v, want %v", timeout, mcp.DefaultHealthTimeout)
		}
		return mcp.HealthResult{OK: true, ToolCount: 3, Latency: 15 * time.Millisecond}
	}

	h.Submit("/marketplace installed")
	h.Engine().RenderNow()
	h.Engine().DispatchEvent(term.KeyEvent{Code: term.KeyRune, Rune: 't', Mod: term.ModCtrl})
	h.Engine().RenderNow()
	if probed != "health-srv" {
		t.Fatalf("Ctrl+T probed %q, want health-srv", probed)
	}
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "✓ ok") {
		t.Fatalf("ok badge missing after Ctrl+T:\n%s", screen)
	}

	// The row badge also reflects an in-flight probe and a failed one.
	h.marketplaceHealth["health-srv"] = marketplaceHealthEntry{checking: true}
	h.activeMarketplacePanel.Reload(h.activeMarketplaceBuild())
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "… checking") {
		t.Fatalf("checking badge missing:\n%s", screen)
	}
	h.marketplaceHealth["health-srv"] = marketplaceHealthEntry{result: mcp.HealthResult{Err: "boom"}}
	h.activeMarketplacePanel.Reload(h.activeMarketplaceBuild())
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "✗ error") {
		t.Fatalf("error badge missing:\n%s", screen)
	}
}

func TestMarketplaceTestCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	secret.ResetDefault()
	t.Cleanup(secret.ResetDefault)
	h, ht := newMarketplaceTestHost(t, 120, 40)

	if err := h.mcp.AddServer("health-srv", mcp.ServerConfig{
		Name: "health-srv", Type: mcp.TransportSTDIO, Command: "fake-health-server",
	}, mcp.ScopeUser); err != nil {
		t.Fatalf("AddServer: %v", err)
	}

	h.marketplaceHealthFn = func(_ context.Context, _ mcp.ServerConfig, _ time.Duration) mcp.HealthResult {
		return mcp.HealthResult{OK: true, ToolCount: 4, Latency: 5 * time.Millisecond}
	}
	h.Submit("/marketplace test health-srv")
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "healthy") || !strings.Contains(screen, "4 tools") {
		t.Fatalf("healthy result missing:\n%s", screen)
	}

	h.marketplaceHealthFn = func(_ context.Context, _ mcp.ServerConfig, _ time.Duration) mcp.HealthResult {
		return mcp.HealthResult{Err: "connection refused"}
	}
	h.Submit("/marketplace test health-srv")
	h.Engine().RenderNow()
	screen = strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "unhealthy") || !strings.Contains(screen, "connection refused") {
		t.Fatalf("unhealthy result missing:\n%s", screen)
	}

	h.Submit("/marketplace test does-not-exist-xyz")
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "MCP server not installed") {
		t.Fatalf("missing not-installed notice:\n%s", screen)
	}

	h.Submit("/marketplace test")
	h.Engine().RenderNow()
	if screen = strings.Join(ht.ScreenLines(), "\n"); !strings.Contains(screen, "/marketplace test") {
		t.Fatalf("usage missing the test line:\n%s", screen)
	}
}
