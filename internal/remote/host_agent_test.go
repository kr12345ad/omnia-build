package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/genai-io/sdk-go/pkg/ai"
)

type computerChangeRecorder struct {
	mu     sync.Mutex
	events [][]Computer
}

func (r *computerChangeRecorder) record(list []Computer) {
	cp := make([]Computer, len(list))
	copy(cp, list)
	r.mu.Lock()
	r.events = append(r.events, cp)
	r.mu.Unlock()
}

func (r *computerChangeRecorder) sawLen(n int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if len(ev) == n {
			return true
		}
	}
	return false
}

type statusRecorder struct {
	mu     sync.Mutex
	events []AgentStatus
}

func (r *statusRecorder) record(s AgentStatus) {
	cp := s
	if s.Peers != nil {
		cp.Peers = append([]Computer(nil), s.Peers...)
	}
	r.mu.Lock()
	r.events = append(r.events, cp)
	r.mu.Unlock()
}

func (r *statusRecorder) sawConnected(connected bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.Connected == connected {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve TCP port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func startHostWithRetry(t *testing.T, opts HostOptions) *Host {
	t.Helper()
	var lastErr error
	for i := 0; i < 30; i++ {
		h, err := StartHost(opts)
		if err == nil {
			return h
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("StartHost: %v", lastErr)
	return nil
}

const bigOutputUnit = "0123456789abcdef"

func testExecutor(side, cwd string) ToolExecutor {
	return func(ctx context.Context, toolName string, params map[string]any, gotCwd string) (toolresult.ToolResult, error) {
		switch toolName {
		case "Echo":
			return toolresult.ToolResult{
				Success: true,
				Output:  side + ":" + fmt.Sprint(params["value"]),
				Metadata: toolresult.ResultMetadata{
					Title:      "Echo",
					Icon:       "x",
					Subtitle:   gotCwd,
					Size:       42,
					Duration:   1500 * time.Millisecond,
					LineCount:  3,
					ItemCount:  2,
					StatusCode: 201,
					Truncated:  true,
				},
				Lines:  []toolresult.ContentLine{{LineNo: 1, Text: "line-one", Type: toolresult.LineMatch, File: "f.go"}},
				Images: []ai.Image{{MediaType: "image/png", Data: "aGVsbG8=", FileName: "x.png"}},
				Details: map[string]any{
					"from":  side,
					"count": float64(2),
				},
			}, nil
		case "Cwd":
			return toolresult.ToolResult{Success: true, Output: gotCwd}, nil
		case "FailResult":
			return toolresult.ToolResult{Success: false, Error: side + " denied"}, nil
		case "Boom":
			return toolresult.ToolResult{}, fmt.Errorf("%s boom failed", side)
		case "BadDetails":
			return toolresult.ToolResult{Success: true, Output: side, Details: func() {}}, nil
		case "Big":
			return toolresult.ToolResult{Success: true, Output: strings.Repeat(bigOutputUnit, 8*1024)}, nil
		case "Wait":
			<-ctx.Done()
			return toolresult.ToolResult{}, ctx.Err()
		default:
			return toolresult.ToolResult{Success: false, Error: "unknown test tool " + toolName}, nil
		}
	}
}

func assertRichResult(t *testing.T, res toolresult.ToolResult, side, wantOutput, wantCwd string) {
	t.Helper()
	if !res.Success {
		t.Fatalf("result not successful: %+v", res)
	}
	if res.Output != wantOutput {
		t.Fatalf("Output = %q, want %q", res.Output, wantOutput)
	}
	wantMeta := toolresult.ResultMetadata{
		Title: "Echo", Icon: "x", Subtitle: wantCwd, Size: 42,
		Duration: 1500 * time.Millisecond, LineCount: 3, ItemCount: 2,
		StatusCode: 201, Truncated: true,
	}
	if res.Metadata != wantMeta {
		t.Fatalf("Metadata = %+v, want %+v", res.Metadata, wantMeta)
	}
	if len(res.Lines) != 1 {
		t.Fatalf("Lines = %+v, want 1 line", res.Lines)
	}
	wantLine := toolresult.ContentLine{LineNo: 1, Text: "line-one", Type: toolresult.LineMatch, File: "f.go"}
	if res.Lines[0] != wantLine {
		t.Fatalf("Line = %+v, want %+v", res.Lines[0], wantLine)
	}
	if len(res.Images) != 1 || res.Images[0] != (ai.Image{MediaType: "image/png", Data: "aGVsbG8=", FileName: "x.png"}) {
		t.Fatalf("Images = %+v", res.Images)
	}
	raw, ok := res.Details.(json.RawMessage)
	if !ok {
		t.Fatalf("Details type = %T, want json.RawMessage", res.Details)
	}
	var details map[string]any
	if err := json.Unmarshal(raw, &details); err != nil {
		t.Fatalf("Details JSON invalid: %v (%s)", err, raw)
	}
	if details["from"] != side || details["count"] != float64(2) {
		t.Fatalf("Details = %v, want from=%s count=2", details, side)
	}
}

type pairOutcome struct {
	cfg AgentConfig
	err error
}

func startPair(t *testing.T, agent *Agent, pairingValue string) (context.CancelFunc, <-chan pairOutcome) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan pairOutcome, 1)
	go func() {
		cfg, err := agent.Pair(ctx, pairingValue)
		done <- pairOutcome{cfg: cfg, err: err}
	}()
	return cancel, done
}

func TestHostAgentPairSymmetricToolCalls(t *testing.T) {
	dir := t.TempDir()
	hostCwd := t.TempDir()
	agentCwd := t.TempDir()
	pairingsFile := filepath.Join(dir, "host", "pairings.json")
	pairedFile := filepath.Join(dir, "host", "remote-computers.json")
	agentConfigFile := filepath.Join(dir, "agent", "remote-agent.json")

	var hostChanges computerChangeRecorder
	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox", Platform: "darwin", Architecture: "arm64", CWD: hostCwd, Version: "host-1.0"},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: -1,
		PairingsFile:  pairingsFile,
		PairedFile:    pairedFile,
		StunServers:   []string{},
		ToolTimeout:   8 * time.Second,
		Executor:      testExecutor("host", hostCwd),
		OnChange:      hostChanges.record,
	})
	defer host.Close()

	// /health works before pairing.
	resp, err := http.Get(host.URL() + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	var health healthResponse
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode /health: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !health.OK || health.Name != "omnia-remote" {
		t.Fatalf("/health = (%d, %+v)", resp.StatusCode, health)
	}

	offer, pairingValue, err := host.CreatePairingCode("agentbox")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	codeRe := regexp.MustCompile(`^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{6}-[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{2}$`)
	if !codeRe.MatchString(offer.Code) {
		t.Fatalf("offer code %q does not match format", offer.Code)
	}
	if offer.Name != "agentbox" || offer.ExpiresAt <= offer.CreatedAt {
		t.Fatalf("offer = %+v", offer)
	}
	addr, parsedCode, ok := ParsePairingCode(pairingValue)
	if !ok || addr != host.URL() || parsedCode != offer.Code {
		t.Fatalf("pairing value %q parsed to (%q, %q, %v); host URL %q", pairingValue, addr, parsedCode, ok, host.URL())
	}
	if got := host.Pairings(); len(got) != 1 || got[0].Code != offer.Code {
		t.Fatalf("Pairings = %+v", got)
	}

	var agentChanges statusRecorder
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox", Platform: "linux", Architecture: "amd64", CWD: agentCwd, Version: "agent-2.0"},
		ConfigFile:  agentConfigFile,
		StunServers: []string{},
		ToolTimeout: 8 * time.Second,
		Executor:    testExecutor("agent", agentCwd),
		OnChange:    agentChanges.record,
	})
	defer agent.Close()

	cancelPair, pairDone := startPair(t, agent, pairingValue)
	waitFor(t, 20*time.Second, "host and agent connected", func() bool {
		return len(host.Computers()) == 1 && agent.Status().Connected && agent.Status().Paired
	})
	waitFor(t, 5*time.Second, "host OnChange connected event", func() bool {
		return hostChanges.sawLen(1)
	})
	if !agentChanges.sawConnected(true) {
		t.Fatal("agent OnChange never reported a connected status")
	}

	// Host-side view.
	hostComps := host.Computers()
	wantIDPrefix := "remote-"
	if len(hostComps) != 1 {
		t.Fatalf("host Computers = %+v", hostComps)
	}
	peer := hostComps[0]
	if !strings.HasPrefix(peer.ID, wantIDPrefix) || !peer.Connected {
		t.Fatalf("host connected computer = %+v", peer)
	}
	if peer.Name != "agentbox" || peer.Platform != "linux" || peer.Architecture != "amd64" || peer.CWD != agentCwd || peer.Version != "agent-2.0" {
		t.Fatalf("host peer info = %+v", peer)
	}
	paired := host.PairedComputers()
	if len(paired) != 1 || paired[0].ID != peer.ID || !paired[0].Connected {
		t.Fatalf("host PairedComputers = %+v", paired)
	}
	if remoteComps := host.RemoteComputers(); len(remoteComps) != 1 || remoteComps[0].ID != peer.ID || remoteComps[0].Name != "agentbox" || remoteComps[0].Platform != "linux" || remoteComps[0].CWD != agentCwd {
		t.Fatalf("host RemoteComputers = %+v", remoteComps)
	}

	// Agent-side view.
	status := agent.Status()
	if !status.Paired || !status.Connected {
		t.Fatalf("agent status = %+v", status)
	}
	if status.ComputerID != peer.ID {
		t.Fatalf("agent ComputerID = %q, want %q", status.ComputerID, peer.ID)
	}
	if status.ServerURL != host.URL() {
		t.Fatalf("agent ServerURL = %q, want %q", status.ServerURL, host.URL())
	}
	if len(status.Peers) != 1 || status.Peers[0].ID != "host" || status.Peers[0].Name != "hostbox" || status.Peers[0].Platform != "darwin" || status.Peers[0].CWD != hostCwd || !status.Peers[0].Connected {
		t.Fatalf("agent status peers = %+v", status.Peers)
	}
	if comps := agent.Computers(); len(comps) != 1 || comps[0].ID != "host" || comps[0].CWD != hostCwd {
		t.Fatalf("agent Computers = %+v", comps)
	}
	if remoteComps := agent.RemoteComputers(); len(remoteComps) != 1 || remoteComps[0].ID != "host" || remoteComps[0].Name != "hostbox" || remoteComps[0].Platform != "darwin" || remoteComps[0].CWD != hostCwd {
		t.Fatalf("agent RemoteComputers = %+v", remoteComps)
	}

	// Persisted files: agent config and paired computer record with 0600.
	cfgPtr, err := LoadAgentConfig(agentConfigFile)
	if err != nil || cfgPtr == nil {
		t.Fatalf("LoadAgentConfig = (%+v, %v)", cfgPtr, err)
	}
	savedCfg := *cfgPtr
	if savedCfg.ServerURL != host.URL() || savedCfg.ComputerID != peer.ID || savedCfg.Token == "" || savedCfg.Name != "agentbox" {
		t.Fatalf("saved agent config = %+v", savedCfg)
	}
	pairedRecords, err := loadPairedFile(pairedFile)
	if err != nil || len(pairedRecords) != 1 {
		t.Fatalf("loadPairedFile = (%+v, %v)", pairedRecords, err)
	}
	if pairedRecords[0].ID != peer.ID || pairedRecords[0].Token != savedCfg.Token || pairedRecords[0].PairedAt == 0 {
		t.Fatalf("saved paired record = %+v; config token %q", pairedRecords[0], savedCfg.Token)
	}
	for _, p := range []string{agentConfigFile, pairedFile} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s perm = %o, want 600", p, perm)
		}
	}
	// Pairing code was consumed.
	if got := host.Pairings(); len(got) != 0 {
		t.Fatalf("host Pairings after pairing = %+v, want empty", got)
	}

	ctx := context.Background()

	// Host -> Agent rich result round-trip.
	res, err := host.CallTool(ctx, "", "Echo", map[string]any{"value": "one"})
	if err != nil {
		t.Fatalf("host CallTool(empty computer): %v", err)
	}
	assertRichResult(t, res, "agent", "agent:one", agentCwd)

	// Resolution by case-insensitive name and by ID.
	if res, err := host.CallTool(ctx, "AGENTBOX", "Echo", map[string]any{"value": "byname"}); err != nil || res.Output != "agent:byname" {
		t.Fatalf("host CallTool(by name) = (%+v, %v)", res, err)
	}
	if res, err := host.CallTool(ctx, peer.ID, "Echo", map[string]any{"value": "byid"}); err != nil || res.Output != "agent:byid" {
		t.Fatalf("host CallTool(by id) = (%+v, %v)", res, err)
	}
	if res, err := host.CallTool(ctx, "", "Cwd", nil); err != nil || res.Output != agentCwd {
		t.Fatalf("host CallTool(Cwd) = (%+v, %v), want %q", res, err, agentCwd)
	}

	// Agent -> Host rich result round-trip.
	res, err = agent.CallTool(ctx, "", "Echo", map[string]any{"value": "two"})
	if err != nil {
		t.Fatalf("agent CallTool(empty computer): %v", err)
	}
	assertRichResult(t, res, "host", "host:two", hostCwd)
	if res, err := agent.CallTool(ctx, "hostbox", "Echo", map[string]any{"value": "byname"}); err != nil || res.Output != "host:byname" {
		t.Fatalf("agent CallTool(by name) = (%+v, %v)", res, err)
	}
	if res, err := agent.CallTool(ctx, "host", "Echo", map[string]any{"value": "byid"}); err != nil || res.Output != "host:byid" {
		t.Fatalf("agent CallTool(by id) = (%+v, %v)", res, err)
	}
	if res, err := agent.CallTool(ctx, "", "Cwd", nil); err != nil || res.Output != hostCwd {
		t.Fatalf("agent CallTool(Cwd) = (%+v, %v), want %q", res, err, hostCwd)
	}

	// RemoteCall implements the router interface.
	if res, err := host.RemoteCall(ctx, "agentbox", "Echo", map[string]any{"value": "router"}); err != nil || res.Output != "agent:router" {
		t.Fatalf("host RemoteCall = (%+v, %v)", res, err)
	}
	if res, err := agent.RemoteCall(ctx, "hostbox", "Echo", map[string]any{"value": "router"}); err != nil || res.Output != "host:router" {
		t.Fatalf("agent RemoteCall = (%+v, %v)", res, err)
	}

	// Executor errors propagate as errors; failed results stay results.
	if _, err := host.CallTool(ctx, "", "Boom", nil); err == nil || !strings.Contains(err.Error(), "agent boom failed") {
		t.Fatalf("host CallTool(Boom) error = %v", err)
	}
	if _, err := agent.CallTool(ctx, "", "Boom", nil); err == nil || !strings.Contains(err.Error(), "host boom failed") {
		t.Fatalf("agent CallTool(Boom) error = %v", err)
	}
	if res, err := host.CallTool(ctx, "", "FailResult", nil); err != nil || res.Success || res.Error != "agent denied" {
		t.Fatalf("host CallTool(FailResult) = (%+v, %v)", res, err)
	}
	if res, err := agent.CallTool(ctx, "", "BadDetails", nil); err != nil || !res.Success || res.Details != nil {
		t.Fatalf("agent CallTool(BadDetails) = (%+v, %v), want nil Details", res, err)
	}

	// Large (>100KB) outputs round-trip in both directions.
	wantBig := strings.Repeat(bigOutputUnit, 8*1024)
	if res, err := host.CallTool(ctx, "", "Big", nil); err != nil || res.Output != wantBig {
		t.Fatalf("host CallTool(Big) len=%d err=%v, want len=%d", len(res.Output), err, len(wantBig))
	}
	if res, err := agent.CallTool(ctx, "", "Big", nil); err != nil || res.Output != wantBig {
		t.Fatalf("agent CallTool(Big) len=%d err=%v, want len=%d", len(res.Output), err, len(wantBig))
	}

	// Unknown computer / not connected errors.
	if _, err := host.CallTool(ctx, "nope", "Echo", nil); err == nil {
		t.Fatal("host CallTool(unknown computer) succeeded")
	}
	if _, err := agent.CallTool(ctx, "nope", "Echo", nil); err == nil {
		t.Fatal("agent CallTool(unknown computer) succeeded")
	}

	// Caller context timeout cancels the call with an error.
	callCtx, cancelCall := context.WithTimeout(ctx, 120*time.Millisecond)
	_, err = host.CallTool(callCtx, "", "Wait", nil)
	cancelCall()
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)) {
		t.Fatalf("host CallTool(Wait) error = %v, want deadline/canceled", err)
	}
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if _, err := agent.CallTool(canceledCtx, "", "Echo", nil); err == nil {
		t.Fatal("agent CallTool(canceled ctx) succeeded")
	}

	// Cancel pairing -> session ends, host cleans up, agent keeps paired config.
	cancelPair()
	select {
	case out := <-pairDone:
		if out.err != nil {
			t.Fatalf("Pair returned error after cancel: %v", out.err)
		}
		if out.cfg != savedCfg {
			t.Fatalf("Pair returned cfg %+v, want %+v", out.cfg, savedCfg)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Pair to return")
	}
	waitFor(t, 10*time.Second, "host disconnected", func() bool {
		return len(host.Computers()) == 0
	})
	waitFor(t, 5*time.Second, "host OnChange disconnected event", func() bool {
		return hostChanges.sawLen(1) && hostChanges.sawLen(0)
	})
	waitFor(t, 5*time.Second, "agent disconnected", func() bool {
		st := agent.Status()
		return !st.Connected && len(st.Peers) == 0 && st.Paired
	})
	if !agentChanges.sawConnected(false) {
		t.Fatal("agent OnChange never reported a disconnected status")
	}
	// Paired record survives disconnect.
	paired = host.PairedComputers()
	if len(paired) != 1 || paired[0].ID != peer.ID || paired[0].Connected {
		t.Fatalf("host PairedComputers after disconnect = %+v", paired)
	}
	if _, err := host.CallTool(ctx, "", "Echo", nil); err == nil || !strings.Contains(err.Error(), "specify a computer") {
		t.Fatalf("host CallTool with no connected peers error = %v", err)
	}
}

func TestAgentRunTokenReconnectAndHostRestart(t *testing.T) {
	dir := t.TempDir()
	port := freeTCPPort(t)
	hostCwd := t.TempDir()
	agentCwd := t.TempDir()
	agentCwd2 := t.TempDir()
	pairingsFile := filepath.Join(dir, "pairings.json")
	pairedFile := filepath.Join(dir, "remote-computers.json")
	agentConfigFile := filepath.Join(dir, "remote-agent.json")

	hostOpts := func() HostOptions {
		return HostOptions{
			Info:          LocalInfo{Name: "hostbox", Platform: "darwin", Architecture: "arm64", CWD: hostCwd, Version: "host-1.0"},
			Bind:          "127.0.0.1",
			Port:          port,
			DiscoveryPort: -1,
			PairingsFile:  pairingsFile,
			PairedFile:    pairedFile,
			StunServers:   []string{},
			ToolTimeout:   8 * time.Second,
			Executor:      testExecutor("host", hostCwd),
		}
	}
	host1 := startHostWithRetry(t, hostOpts())

	offer, pairingValue, err := host1.CreatePairingCode("agentbox")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	agent1 := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox", Platform: "linux", Architecture: "amd64", CWD: agentCwd, Version: "agent-1.0"},
		ConfigFile:  agentConfigFile,
		StunServers: []string{},
		ToolTimeout: 8 * time.Second,
		Executor:    testExecutor("agent", agentCwd),
	})
	cancelPair, pairDone := startPair(t, agent1, pairingValue)
	waitFor(t, 20*time.Second, "initial pair connected", func() bool {
		return len(host1.Computers()) == 1 && agent1.Status().Connected
	})
	cfgPtr, err := LoadAgentConfig(agentConfigFile)
	if err != nil || cfgPtr == nil {
		t.Fatalf("LoadAgentConfig = (%+v, %v)", cfgPtr, err)
	}
	savedCfg := *cfgPtr
	if savedCfg.ComputerID == "" || savedCfg.Token == "" || savedCfg.ServerURL != host1.URL() {
		t.Fatalf("saved config = %+v", savedCfg)
	}

	cancelPair()
	select {
	case out := <-pairDone:
		if out.err != nil || out.cfg != savedCfg {
			t.Fatalf("Pair outcome = (%+v, %v), want cfg %+v", out.cfg, out.err, savedCfg)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Pair to return")
	}
	_ = agent1.Close()
	waitFor(t, 10*time.Second, "host1 disconnected after agent close", func() bool {
		return len(host1.Computers()) == 0
	})

	// New Agent instance reconnects with the saved token (Run). It advertises
	// updated info; ID/token must stay the same.
	agent2 := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agent-renamed", Platform: "freebsd", Architecture: "riscv64", CWD: agentCwd2, Version: "agent-2.0"},
		ConfigFile:  agentConfigFile,
		StunServers: []string{},
		ToolTimeout: 8 * time.Second,
		Executor:    testExecutor("agent", agentCwd2),
	})
	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- agent2.Run(runCtx) }()
	defer func() {
		cancelRun()
		_ = agent2.Close()
	}()

	waitFor(t, 20*time.Second, "agent2 token reconnect", func() bool {
		return agent2.Status().Connected && len(host1.Computers()) == 1
	})
	comps := host1.Computers()
	if comps[0].ID != savedCfg.ComputerID || comps[0].Name != "agent-renamed" || comps[0].Platform != "freebsd" || comps[0].Architecture != "riscv64" || comps[0].CWD != agentCwd2 || comps[0].Version != "agent-2.0" {
		t.Fatalf("reconnected host Computers = %+v", comps)
	}
	if paired := host1.PairedComputers(); len(paired) != 1 || paired[0].ID != savedCfg.ComputerID || !paired[0].Connected {
		t.Fatalf("reconnected host PairedComputers = %+v", paired)
	}
	records, err := loadPairedFile(pairedFile)
	if err != nil || len(records) != 1 || records[0].ID != savedCfg.ComputerID || records[0].Token != savedCfg.Token {
		t.Fatalf("paired file after reconnect = (%+v, %v), want single record token %q", records, err, savedCfg.Token)
	}
	ctx := context.Background()
	if res, err := host1.CallTool(ctx, "", "Cwd", nil); err != nil || res.Output != agentCwd2 {
		t.Fatalf("host1 CallTool(Cwd) = (%+v, %v), want %q", res, err, agentCwd2)
	}
	if res, err := agent2.CallTool(ctx, "", "Echo", map[string]any{"value": "before-restart"}); err != nil || res.Output != "host:before-restart" {
		t.Fatalf("agent2 CallTool(Echo) = (%+v, %v)", res, err)
	}

	// Restart the host on the same address with the persisted paired file;
	// agent2's Run loop should reconnect using its token once the host replies.
	if err := host1.Close(); err != nil {
		t.Fatalf("host1.Close: %v", err)
	}
	waitFor(t, 10*time.Second, "agent2 noticed host1 shutdown", func() bool {
		return !agent2.Status().Connected
	})
	host2 := startHostWithRetry(t, hostOpts())
	defer host2.Close()

	waitFor(t, 20*time.Second, "agent2 reconnect to restarted host", func() bool {
		return agent2.Status().Connected && len(host2.Computers()) == 1
	})
	paired2 := host2.PairedComputers()
	if len(paired2) != 1 || paired2[0].ID != savedCfg.ComputerID || !paired2[0].Connected {
		t.Fatalf("host2 PairedComputers = %+v", paired2)
	}
	if res, err := host2.CallTool(ctx, "", "Echo", map[string]any{"value": "after-restart"}); err != nil || res.Output != "agent:after-restart" {
		t.Fatalf("host2 CallTool(Echo) = (%+v, %v)", res, err)
	}
	if res, err := agent2.CallTool(ctx, "", "Echo", map[string]any{"value": "after-restart"}); err != nil || res.Output != "host:after-restart" {
		t.Fatalf("agent2 CallTool(Echo after restart) = (%+v, %v)", res, err)
	}
	records, err = loadPairedFile(pairedFile)
	if err != nil || len(records) != 1 || records[0].ID != savedCfg.ComputerID || records[0].Token != savedCfg.Token {
		t.Fatalf("paired file after host restart = (%+v, %v)", records, err)
	}
	// Host2 still only knows the original single-use code as consumed.
	if got := host2.Pairings(); len(got) != 0 {
		t.Fatalf("host2 Pairings = %+v, want empty", got)
	}
	_ = offer

	cancelRun()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned error after cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Run to return")
	}
	waitFor(t, 10*time.Second, "host2 disconnected after Run cancel", func() bool {
		return len(host2.Computers()) == 0
	})
}

func TestHostUnpair(t *testing.T) {
	dir := t.TempDir()
	hostCwd := t.TempDir()
	agentCwd := t.TempDir()
	pairedFile := filepath.Join(dir, "remote-computers.json")
	agentConfigFile := filepath.Join(dir, "remote-agent.json")

	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox", Platform: "darwin", CWD: hostCwd},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: -1,
		PairingsFile:  filepath.Join(dir, "pairings.json"),
		PairedFile:    pairedFile,
		StunServers:   []string{},
		ToolTimeout:   5 * time.Second,
		Executor:      testExecutor("host", hostCwd),
	})
	defer host.Close()
	_, pairingValue, err := host.CreatePairingCode("agentbox")
	if err != nil {
		t.Fatal(err)
	}
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox", Platform: "linux", CWD: agentCwd},
		ConfigFile:  agentConfigFile,
		StunServers: []string{},
		ToolTimeout: 5 * time.Second,
		Executor:    testExecutor("agent", agentCwd),
	})
	defer agent.Close()
	cancelPair, pairDone := startPair(t, agent, pairingValue)
	defer cancelPair()
	waitFor(t, 20*time.Second, "connected", func() bool {
		return len(host.Computers()) == 1 && agent.Status().Connected
	})
	id := host.Computers()[0].ID

	if err := host.Unpair(id); err != nil {
		t.Fatalf("Unpair: %v", err)
	}
	if got := host.PairedComputers(); len(got) != 0 {
		t.Fatalf("PairedComputers after Unpair = %+v", got)
	}
	if got := host.Computers(); len(got) != 0 {
		t.Fatalf("Computers after Unpair = %+v", got)
	}
	records, err := loadPairedFile(pairedFile)
	if err != nil || len(records) != 0 {
		t.Fatalf("paired file after Unpair = (%+v, %v), want empty", records, err)
	}
	raw, err := os.ReadFile(pairedFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("paired file content = %q, want []", raw)
	}
	waitFor(t, 10*time.Second, "agent disconnected after unpair", func() bool {
		return !agent.Status().Connected
	})
	ctx := context.Background()
	if _, err := agent.CallTool(ctx, id, "Echo", map[string]any{"value": "x"}); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("agent CallTool after unpair error = %v", err)
	}
	if _, err := host.CallTool(ctx, id, "Echo", nil); err == nil {
		t.Fatal("host CallTool on unpaired computer succeeded")
	}
	select {
	case out := <-pairDone:
		if out.err != nil {
			t.Fatalf("Pair returned error after host unpair: %v", out.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Pair to return after unpair")
	}
	if err := host.Unpair(id); err == nil {
		t.Fatal("Unpair unknown id returned nil error")
	}
}

func TestHostHTTPValidationAndExpiry(t *testing.T) {
	dir := t.TempDir()
	pairingsFile := filepath.Join(dir, "host", "pairings.json")
	pairedFile := filepath.Join(dir, "host", "remote-computers.json")
	now := time.Now()
	expiredOffers := []PairingOffer{{
		Code:      "ABCDEF-GH",
		Name:      "expired",
		CreatedAt: now.Add(-20 * time.Minute).UnixMilli(),
		ExpiresAt: now.Add(-10 * time.Minute).UnixMilli(),
	}}
	data, err := json.MarshalIndent(expiredOffers, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(pairingsFile, data, 0o600); err != nil {
		t.Fatal(err)
	}

	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox", Platform: "darwin"},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: -1,
		PairingsFile:  pairingsFile,
		PairedFile:    pairedFile,
		StunServers:   []string{},
	})
	defer host.Close()

	post := func(method, path, body string) (int, errorResponse) {
		t.Helper()
		req, err := http.NewRequest(method, host.URL()+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		var apiErr errorResponse
		_ = json.Unmarshal(raw, &apiErr)
		return resp.StatusCode, apiErr
	}

	if code, apiErr := post(http.MethodPost, "/offer", "{not json"); code != http.StatusBadRequest || apiErr.OK || apiErr.Error == "" {
		t.Fatalf("invalid JSON: status=%d body=%+v", code, apiErr)
	}
	if code, _ := post(http.MethodPost, "/offer", `{"type":"answer","sdp":"v=0","code":"ABCDEF-GH"}`); code != http.StatusBadRequest {
		t.Fatalf("wrong type status = %d, want 400", code)
	}
	if code, _ := post(http.MethodPost, "/offer", `{"type":"offer","sdp":"  ","code":"ABCDEF-GH"}`); code != http.StatusBadRequest {
		t.Fatalf("empty sdp status = %d, want 400", code)
	}
	if code, _ := post(http.MethodGet, "/offer", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /offer status = %d, want 405", code)
	}
	if code, _ := post(http.MethodPost, "/offer", `{"type":"offer","sdp":"v=0","computer":{"name":"x"}}`); code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", code)
	}
	if code, _ := post(http.MethodPost, "/offer", `{"type":"offer","sdp":"v=0","token":"not-a-real-token","computer":{"name":"x"}}`); code != http.StatusUnauthorized {
		t.Fatalf("unknown token status = %d, want 401", code)
	}
	if code, apiErr := post(http.MethodPost, "/offer", `{"type":"offer","sdp":"v=0","code":"QWER-TYUI","computer":{"name":"x"}}`); code != http.StatusNotFound || apiErr.Code != "pairing_not_found" || apiErr.OK {
		t.Fatalf("unknown code = (%d, %+v), want 404 pairing_not_found", code, apiErr)
	}
	if code, apiErr := post(http.MethodPost, "/offer", `{"type":"offer","sdp":"v=0","code":"ABCDEF-GH","computer":{"name":"x"}}`); code != http.StatusGone || apiErr.Code != "pairing_expired" || apiErr.OK {
		t.Fatalf("expired code = (%d, %+v), want 410 pairing_expired", code, apiErr)
	}
	if got := host.PairedComputers(); len(got) != 0 {
		t.Fatalf("invalid offers created paired records: %+v", got)
	}

	// A valid code is consumed when claimed even if the SDP is invalid; a
	// subsequent attempt sees pairing_not_found.
	offer, _, err := host.CreatePairingCode("single-use")
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"type":"offer","sdp":"not valid sdp","code":%q,"computer":{"name":"x"}}`, offer.Code)
	if code, _ := post(http.MethodPost, "/offer", body); code == http.StatusOK {
		t.Fatal("offer with invalid SDP unexpectedly succeeded")
	}
	if still := host.Pairings(); len(still) != 0 {
		t.Fatalf("pairing code was not consumed: %+v", still)
	}
	body2 := fmt.Sprintf(`{"type":"offer","sdp":"v=0","code":%q,"computer":{"name":"x"}}`, offer.Code)
	if code, apiErr := post(http.MethodPost, "/offer", body2); code != http.StatusNotFound || apiErr.Code != "pairing_not_found" {
		t.Fatalf("reused code = (%d, %+v), want 404 pairing_not_found", code, apiErr)
	}
	if got := host.PairedComputers(); len(got) != 0 {
		t.Fatalf("failed SDP pairing persisted a record: %+v", got)
	}
}

func TestHostPairingCodePersistenceAndInMemory(t *testing.T) {
	dir := t.TempDir()
	pairingsFile := filepath.Join(dir, "pairings.json")

	host1 := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		PairingsFile:  pairingsFile,
		PairedFile:    filepath.Join(dir, "paired.json"),
		StunServers:   []string{},
	})
	offer, value, err := host1.CreatePairingCode("persisted")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	if value != FormatPairingCode(host1.URL(), offer.Code) {
		t.Fatalf("pairing value = %q", value)
	}
	if err := host1.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := host1.CreatePairingCode("after-close"); err == nil {
		t.Fatal("CreatePairingCode after Close succeeded")
	}
	if host1.CancelPairingCode(offer.Code) {
		t.Fatal("CancelPairingCode after Close returned true")
	}

	host2 := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		PairingsFile:  pairingsFile,
		PairedFile:    filepath.Join(dir, "paired.json"),
		StunServers:   []string{},
	})
	defer host2.Close()
	loaded := host2.Pairings()
	if len(loaded) != 1 || loaded[0].Code != offer.Code || loaded[0].Name != "persisted" {
		t.Fatalf("Pairings after restart = %+v", loaded)
	}
	if !host2.CancelPairingCode(loaded[0].Code) {
		t.Fatal("CancelPairingCode returned false")
	}
	if got := host2.Pairings(); len(got) != 0 {
		t.Fatalf("Pairings after cancel = %+v", got)
	}
	if host2.CancelPairingCode(loaded[0].Code) {
		t.Fatal("second CancelPairingCode returned true")
	}

	// Empty PairingsFile/PairedFile disables persistence (in-memory).
	mem := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "mem"},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: -1,
		StunServers:   []string{},
	})
	defer mem.Close()
	if memOffer, _, err := mem.CreatePairingCode("memory"); err != nil || memOffer.Code == "" {
		t.Fatalf("in-memory CreatePairingCode = (%+v, %v)", memOffer, err)
	}
	if len(mem.Pairings()) != 1 {
		t.Fatalf("in-memory Pairings = %+v", mem.Pairings())
	}
}

func TestStunServerDefaults(t *testing.T) {
	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "stun-default"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
	})
	defer host.Close()
	if len(host.stun) != len(StunServers) {
		t.Fatalf("host default stun = %v", host.stun)
	}
	for i := range StunServers {
		if host.stun[i] != StunServers[i] {
			t.Fatalf("host default stun[%d] = %q, want %q", i, host.stun[i], StunServers[i])
		}
	}

	custom := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "stun-custom"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		StunServers:   []string{"stun:example.org:3478"},
	})
	defer custom.Close()
	if len(custom.stun) != 1 || custom.stun[0] != "stun:example.org:3478" {
		t.Fatalf("host custom stun = %v", custom.stun)
	}

	none := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "stun-none"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		StunServers:   []string{},
	})
	defer none.Close()
	if len(none.stun) != 0 {
		t.Fatalf("host empty stun = %v, want none", none.stun)
	}

	defaultAgent := NewAgent(AgentOptions{StunServers: nil})
	if len(defaultAgent.stun) != len(StunServers) {
		t.Fatalf("agent default stun = %v", defaultAgent.stun)
	}
	noStunAgent := NewAgent(AgentOptions{StunServers: []string{}})
	if len(noStunAgent.stun) != 0 {
		t.Fatalf("agent empty stun = %v, want none", noStunAgent.stun)
	}
	customAgent := NewAgent(AgentOptions{StunServers: []string{"stun:custom:1234"}})
	if len(customAgent.stun) != 1 || customAgent.stun[0] != "stun:custom:1234" {
		t.Fatalf("agent custom stun = %v", customAgent.stun)
	}
}

func TestAgentRunWithoutConfigErrors(t *testing.T) {
	dir := t.TempDir()
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox"},
		ConfigFile:  filepath.Join(dir, "missing.json"),
		StunServers: []string{},
	})
	defer agent.Close()
	if err := agent.Run(context.Background()); err == nil {
		t.Fatal("Run without saved config succeeded")
	}
	if _, err := agent.Pair(context.Background(), "not a pairing value"); err == nil {
		t.Fatal("Pair with invalid input succeeded")
	}
	// Empty ConfigFile disables persistence and Run cannot load anything.
	noFileAgent := NewAgent(AgentOptions{ConfigFile: "", StunServers: []string{}})
	defer noFileAgent.Close()
	if err := noFileAgent.Run(context.Background()); err == nil {
		t.Fatal("Run with empty ConfigFile succeeded")
	}
}

func TestAgentPairInvalidInputDoesNotCreateConfig(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "remote-agent.json")
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox"},
		ConfigFile:  configFile,
		StunServers: []string{},
	})
	defer agent.Close()
	if _, err := agent.Pair(context.Background(), "nonsense"); err == nil {
		t.Fatal("Pair(invalid) succeeded")
	}
	if _, err := os.Stat(configFile); !os.IsNotExist(err) {
		t.Fatalf("config file exists after failed pairing: %v", err)
	}
	// A dead signaling address yields an error, not a config file.
	if _, err := agent.Pair(context.Background(), "http://127.0.0.1:1#ABCDEF-GH"); err == nil {
		t.Fatal("Pair(dead address) succeeded")
	}
	if _, err := os.Stat(configFile); !os.IsNotExist(err) {
		t.Fatalf("config file exists after failed pairing: %v", err)
	}
	if status := agent.Status(); status.Paired || status.Connected || status.LastError == "" {
		t.Fatalf("status after failed pairing = %+v", status)
	}
}

func TestPairViaUDPDiscovery(t *testing.T) {
	dir := t.TempDir()
	hostCwd := t.TempDir()
	agentCwd := t.TempDir()
	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox", Platform: "darwin", CWD: hostCwd},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: 0, // default DiscoveryPort
		PairingsFile:  filepath.Join(dir, "pairings.json"),
		PairedFile:    filepath.Join(dir, "paired.json"),
		StunServers:   []string{},
		ToolTimeout:   8 * time.Second,
		Executor:      testExecutor("host", hostCwd),
	})
	defer host.Close()
	if host.discovery == nil {
		t.Skipf("UDP discovery port %d unavailable (busy); skipping discovery pairing test", DiscoveryPort)
	}
	offer, _, err := host.CreatePairingCode("agentbox")
	if err != nil {
		t.Fatal(err)
	}

	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox", Platform: "linux", CWD: agentCwd},
		ConfigFile:  filepath.Join(dir, "remote-agent.json"),
		StunServers: []string{},
		ToolTimeout: 8 * time.Second,
		Executor:    testExecutor("agent", agentCwd),
	})
	defer agent.Close()
	cancelPair, pairDone := startPair(t, agent, offer.Code) // bare code -> UDP discovery
	defer cancelPair()
	waitFor(t, 25*time.Second, "discovery pairing connected", func() bool {
		return len(host.Computers()) == 1 && agent.Status().Connected
	})
	if status := agent.Status(); status.ServerURL != host.URL() {
		t.Fatalf("discovered ServerURL = %q, want %q", status.ServerURL, host.URL())
	}
	if res, err := host.CallTool(context.Background(), "", "Echo", map[string]any{"value": "discovered"}); err != nil || res.Output != "agent:discovered" {
		t.Fatalf("host CallTool after discovery = (%+v, %v)", res, err)
	}
	cancelPair()
	select {
	case out := <-pairDone:
		if out.err != nil {
			t.Fatalf("Pair via discovery error: %v", out.err)
		}
		if out.cfg.ComputerID == "" || out.cfg.ServerURL != host.URL() {
			t.Fatalf("Pair via discovery cfg = %+v", out.cfg)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for discovery Pair to return")
	}
}
