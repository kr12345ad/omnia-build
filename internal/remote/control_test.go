package remote

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

type controlRecorder struct {
	mu        sync.Mutex
	requests  []PermissionRequest
	responses []PermissionResponse
	resolved  []PermissionResolved
	turns     []TurnStatus
	prompts   []string
}

func (r *controlRecorder) handlers() ControlHandlers {
	return ControlHandlers{
		OnPermissionRequest: func(req PermissionRequest) {
			r.mu.Lock()
			r.requests = append(r.requests, req)
			r.mu.Unlock()
		},
		OnPermissionResponse: func(resp PermissionResponse) {
			r.mu.Lock()
			r.responses = append(r.responses, resp)
			r.mu.Unlock()
		},
		OnPermissionResolved: func(res PermissionResolved) {
			r.mu.Lock()
			r.resolved = append(r.resolved, res)
			r.mu.Unlock()
		},
		OnTurnStatus: func(status TurnStatus) {
			r.mu.Lock()
			r.turns = append(r.turns, status)
			r.mu.Unlock()
		},
		OnPromptSubmit: func(text string) {
			r.mu.Lock()
			r.prompts = append(r.prompts, text)
			r.mu.Unlock()
		},
	}
}

func (r *controlRecorder) count(kind string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch kind {
	case "request":
		return len(r.requests)
	case "response":
		return len(r.responses)
	case "resolved":
		return len(r.resolved)
	case "turn":
		return len(r.turns)
	case "prompt":
		return len(r.prompts)
	}
	return 0
}

func (r *controlRecorder) snapshot() ([]PermissionRequest, []PermissionResponse, []PermissionResolved, []TurnStatus, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]PermissionRequest(nil), r.requests...),
		append([]PermissionResponse(nil), r.responses...),
		append([]PermissionResolved(nil), r.resolved...),
		append([]TurnStatus(nil), r.turns...),
		append([]string(nil), r.prompts...)
}

func TestControlMessageJSONRoundTrip(t *testing.T) {
	cases := []rpcMessage{
		{
			Type:    rpcTypePermissionRequest,
			ID:      "perm-1",
			Tool:    "Bash",
			Summary: "Run the test suite",
			Args:    map[string]any{"command": "go test ./...", "timeout": float64(30)},
			Expires: 1234567890,
		},
		{Type: rpcTypePermissionResponse, ID: "perm-1", Decision: PermissionAllow, Note: PermissionNoteSession},
		{Type: rpcTypePermissionResponse, ID: "perm-1", Decision: PermissionDeny},
		{Type: rpcTypePermissionResolved, ID: "perm-1", Decision: PermissionResolvedWithdrawn, Note: "expired"},
		{Type: rpcTypeTurnStatus, State: TurnDone, Summary: "tests passed"},
		{Type: rpcTypePromptSubmit, Text: "follow up on the failing test"},
	}
	for _, want := range cases {
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatalf("marshal %s: %v", want.Type, err)
		}
		var got rpcMessage
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal %s: %v", want.Type, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s round trip = %+v, want %+v", want.Type, got, want)
		}
	}
}

func TestDispatchControlValidatesMessages(t *testing.T) {
	var rec controlRecorder
	control := rec.handlers()

	dispatchControl(control, rpcMessage{Type: rpcTypePermissionRequest, ID: "perm-1", Tool: "Bash", Summary: "go test", Args: map[string]any{"command": "go test"}})
	dispatchControl(control, rpcMessage{Type: rpcTypePermissionRequest, Tool: "Bash"}) // missing ID
	dispatchControl(control, rpcMessage{Type: rpcTypePermissionResponse, ID: "perm-1", Decision: PermissionAllow, Note: " session "})
	dispatchControl(control, rpcMessage{Type: rpcTypePermissionResponse, ID: "perm-1", Decision: "maybe"}) // invalid decision
	dispatchControl(control, rpcMessage{Type: rpcTypePermissionResponse, Decision: PermissionDeny})        // missing ID
	dispatchControl(control, rpcMessage{Type: rpcTypePermissionResolved, ID: "perm-1", Decision: PermissionResolvedDenied})
	dispatchControl(control, rpcMessage{Type: rpcTypeTurnStatus, State: "RUNNING", Summary: "working"})
	dispatchControl(control, rpcMessage{Type: rpcTypeTurnStatus, State: "unknown"}) // invalid state
	dispatchControl(control, rpcMessage{Type: rpcTypePromptSubmit, Text: "  hello  "})
	dispatchControl(control, rpcMessage{Type: rpcTypePromptSubmit, Text: "   "}) // empty

	requests, responses, resolved, turns, prompts := rec.snapshot()
	if len(requests) != 1 || requests[0].ID != "perm-1" || requests[0].Tool != "Bash" || requests[0].Args["command"] != "go test" {
		t.Fatalf("requests = %+v", requests)
	}
	if len(responses) != 1 || responses[0].Decision != PermissionAllow || responses[0].Note != PermissionNoteSession {
		t.Fatalf("responses = %+v", responses)
	}
	if len(resolved) != 1 || resolved[0].Decision != PermissionResolvedDenied {
		t.Fatalf("resolved = %+v", resolved)
	}
	if len(turns) != 1 || turns[0].State != TurnRunning || turns[0].Summary != "working" {
		t.Fatalf("turns = %+v", turns)
	}
	if len(prompts) != 1 || prompts[0] != "hello" {
		t.Fatalf("prompts = %+v", prompts)
	}
}

func TestPeerControlDispatchSkipsClosedConnection(t *testing.T) {
	var got int
	p := &peerConn{
		closed: make(chan struct{}),
		onControl: func(*peerConn, rpcMessage) {
			got++
		},
	}
	p.handleRPC(rpcMessage{Type: rpcTypeTurnStatus, State: TurnDone})
	if got != 1 {
		t.Fatalf("open peer dispatched %d control messages, want 1", got)
	}
	close(p.closed)
	p.handleRPC(rpcMessage{Type: rpcTypeTurnStatus, State: TurnDone})
	if got != 1 {
		t.Fatalf("closed peer dispatched %d control messages, want 1", got)
	}
}

func TestHostAgentControlBridge(t *testing.T) {
	dir := t.TempDir()
	hostCwd := t.TempDir()
	agentCwd := t.TempDir()
	var hostEvents, agentEvents controlRecorder

	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "hostbox", Platform: "darwin", CWD: hostCwd},
		Bind:          "127.0.0.1",
		Port:          0,
		DiscoveryPort: -1,
		PairingsFile:  filepath.Join(dir, "pairings.json"),
		PairedFile:    filepath.Join(dir, "paired.json"),
		StunServers:   []string{},
		ToolTimeout:   5 * time.Second,
		Executor:      testExecutor("host", hostCwd),
		Control:       hostEvents.handlers(),
	})
	defer host.Close()
	_, pairingValue, err := host.CreatePairingCode("agentbox")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agentbox", Platform: "linux", CWD: agentCwd},
		ConfigFile:  filepath.Join(dir, "remote-agent.json"),
		StunServers: []string{},
		ToolTimeout: 5 * time.Second,
		Executor:    testExecutor("agent", agentCwd),
		Control:     agentEvents.handlers(),
	})
	defer agent.Close()
	cancelPair, _ := startPair(t, agent, pairingValue)
	defer cancelPair()
	waitFor(t, 20*time.Second, "host and agent connected", func() bool {
		return len(host.Computers()) == 1 && agent.Status().Connected
	})

	request := PermissionRequest{
		ID:      "perm-1",
		Tool:    "Bash",
		Summary: "go test ./...",
		Args:    map[string]any{"command": "go test ./..."},
		Expires: time.Now().Add(time.Minute).UnixMilli(),
	}
	if sent := agent.BroadcastPermissionRequest(request); sent != 1 {
		t.Fatalf("agent BroadcastPermissionRequest sent = %d, want 1", sent)
	}
	if sent := host.BroadcastPermissionResponse(PermissionResponse{ID: "perm-1", Decision: PermissionAllow, Note: PermissionNoteSession}); sent != 1 {
		t.Fatalf("host BroadcastPermissionResponse sent = %d, want 1", sent)
	}
	if sent := host.BroadcastPermissionResolved(PermissionResolved{ID: "perm-1", Decision: PermissionResolvedAllowed}); sent != 1 {
		t.Fatalf("host BroadcastPermissionResolved sent = %d, want 1", sent)
	}
	if sent := agent.BroadcastTurnStatus(TurnStatus{State: TurnRunning, Summary: "working"}); sent != 1 {
		t.Fatalf("agent BroadcastTurnStatus sent = %d, want 1", sent)
	}
	if name, err := host.SendPromptSubmit("  next step  "); err != nil || name != "agentbox" {
		t.Fatalf("host SendPromptSubmit = (%q, %v), want agentbox", name, err)
	}

	waitFor(t, 10*time.Second, "control messages delivered", func() bool {
		return hostEvents.count("request") == 1 &&
			agentEvents.count("response") == 1 &&
			agentEvents.count("resolved") == 1 &&
			hostEvents.count("turn") == 1 &&
			agentEvents.count("prompt") == 1
	})
	requests, _, _, _, _ := hostEvents.snapshot()
	if !reflect.DeepEqual(requests[0], request) {
		t.Fatalf("permission request = %+v, want %+v", requests[0], request)
	}
	_, responses, resolved, _, _ := agentEvents.snapshot()
	if responses[0].ID != "perm-1" || responses[0].Decision != PermissionAllow || responses[0].Note != PermissionNoteSession {
		t.Fatalf("permission response = %+v", responses[0])
	}
	if resolved[0].ID != "perm-1" || resolved[0].Decision != PermissionResolvedAllowed {
		t.Fatalf("permission resolved = %+v", resolved[0])
	}
	_, _, _, turns, _ := hostEvents.snapshot()
	_, _, _, _, prompts := agentEvents.snapshot()
	if turns[0].State != TurnRunning || turns[0].Summary != "working" || prompts[0] != "next step" {
		t.Fatalf("turn=%+v prompt=%q", turns[0], prompts[0])
	}

	// Messages that arrive after the computer is unpaired are ignored: the
	// transport is closed, and the bridge re-checks pairing before dispatch.
	host.mu.Lock()
	entryID := ""
	var staleHostPeer *peerConn
	for id, entry := range host.entries {
		entryID = id
		staleHostPeer = entry.peer
	}
	host.mu.Unlock()
	agent.mu.Lock()
	staleAgentPeer := agent.peer
	agent.mu.Unlock()
	if staleHostPeer == nil || staleAgentPeer == nil {
		t.Fatal("expected live peers before unpair")
	}
	if err := host.Unpair(entryID); err != nil {
		t.Fatalf("Unpair: %v", err)
	}
	waitFor(t, 10*time.Second, "agent disconnected", func() bool {
		return !agent.Status().Connected
	})
	beforeHost := hostEvents.count("response")
	beforeAgent := agentEvents.count("request")
	staleHostPeer.handleRPC(rpcMessage{Type: rpcTypePermissionResponse, ID: "perm-1", Decision: PermissionAllow})
	agent.deliverControl(staleAgentPeer, rpcMessage{Type: rpcTypePermissionRequest, ID: "perm-2", Tool: "Bash"})
	if got := hostEvents.count("response"); got != beforeHost {
		t.Fatalf("unpaired host peer delivered %d responses, want %d", got, beforeHost)
	}
	if got := agentEvents.count("request"); got != beforeAgent {
		t.Fatalf("unpaired agent peer delivered %d requests, want %d", got, beforeAgent)
	}
	if sent := host.BroadcastPermissionRequest(PermissionRequest{ID: "perm-3"}); sent != 0 {
		t.Fatalf("host broadcast after unpair sent = %d, want 0", sent)
	}
	if _, err := agent.SendPromptSubmit("ignored"); err == nil {
		t.Fatal("agent SendPromptSubmit after unpair succeeded")
	}
}

func TestControlBridgeInMemoryHost(t *testing.T) {
	// A host with no paired computers accepts broadcasts as no-ops rather than
	// panicking on a nil control handler.
	host := startHostWithRetry(t, HostOptions{
		Info:          LocalInfo{Name: "solo"},
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		StunServers:   []string{},
	})
	defer host.Close()
	if got := host.BroadcastPermissionRequest(PermissionRequest{ID: "perm-1"}); got != 0 {
		t.Fatalf("broadcast with no peers = %d, want 0", got)
	}
	if _, err := host.SendPromptSubmit(""); err == nil {
		t.Fatal("empty prompt submit succeeded")
	}
	if _, err := host.SendPromptSubmit("hello"); err == nil {
		t.Fatal("prompt submit with no peers succeeded")
	}
}
