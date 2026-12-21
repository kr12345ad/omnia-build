package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/pion/webrtc/v4"
)

// AgentStatus is a snapshot of a joiner Agent's state.
type AgentStatus struct {
	Paired     bool       `json:"paired"`
	Connected  bool       `json:"connected"`
	ComputerID string     `json:"computerId,omitempty"`
	ServerURL  string     `json:"serverUrl,omitempty"`
	Peers      []Computer `json:"peers,omitempty"`
	LastError  string     `json:"lastError,omitempty"`
}

// AgentOptions configures an Agent. ConfigFile empty disables persistence and
// loading of the agent config file; pass DefaultAgentConfigFile() in normal
// use.
type AgentOptions struct {
	Info        LocalInfo
	ConfigFile  string
	StunServers []string      // nil = package StunServers; non-nil replaces; empty slice = no STUN for tests
	ToolTimeout time.Duration // 0 = 5 minutes
	Executor    ToolExecutor  // nil = DefaultToolExecutor
	Control     ControlHandlers
	OnChange    func(AgentStatus)
	Log         func(string)
}

// Agent is the joining side of a remote pairing, used by the TUI /pair card.
// Once paired, both peers can invoke remote tools on each other symmetrically.
type Agent struct {
	opts        AgentOptions
	stun        []string
	toolTimeout time.Duration
	executor    ToolExecutor
	control     ControlHandlers
	client      *http.Client

	closeOnce sync.Once
	closedCh  chan struct{}

	mu     sync.Mutex
	closed bool
	active bool
	cfg    AgentConfig
	hasCfg bool
	cfgErr error
	status AgentStatus
	peer   *peerConn
	cancel context.CancelFunc
}

// NewAgent constructs an Agent, loading any saved config from opts.ConfigFile.
func NewAgent(opts AgentOptions) *Agent {
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = defaultToolTimeout
	}
	if opts.Executor == nil {
		opts.Executor = DefaultToolExecutor
	}
	a := &Agent{
		opts:        opts,
		stun:        resolveStunServers(opts.StunServers),
		toolTimeout: opts.ToolTimeout,
		executor:    opts.Executor,
		control:     opts.Control,
		client:      &http.Client{Timeout: offerHTTPTimeout},
		closedCh:    make(chan struct{}),
	}
	if strings.TrimSpace(opts.ConfigFile) != "" {
		cfg, err := LoadAgentConfig(opts.ConfigFile)
		if err != nil {
			a.cfgErr = err
		} else if cfg != nil {
			a.cfg = *cfg
			a.hasCfg = true
			a.status.Paired = true
			a.status.ComputerID = cfg.ComputerID
			a.status.ServerURL = cfg.ServerURL
		}
	}
	return a
}

func (a *Agent) logf(format string, args ...any) {
	if a.opts.Log != nil {
		a.opts.Log(fmt.Sprintf(format, args...))
	}
}

func (a *Agent) isClosed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

func (a *Agent) statusSnapshotLocked() AgentStatus {
	s := a.status
	if s.Peers != nil {
		s.Peers = append([]Computer(nil), s.Peers...)
	}
	return s
}

func (a *Agent) emitChange() {
	a.mu.Lock()
	fn := a.opts.OnChange
	s := a.statusSnapshotLocked()
	a.mu.Unlock()
	if fn != nil {
		fn(s)
	}
}

// Status returns a snapshot of the agent's pairing/connection state.
func (a *Agent) Status() AgentStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.statusSnapshotLocked()
}

// Computers returns currently connected peers (the host while connected).
func (a *Agent) Computers() []Computer {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.status.Connected || len(a.status.Peers) == 0 {
		return []Computer{}
	}
	out := make([]Computer, len(a.status.Peers))
	copy(out, a.status.Peers)
	return out
}

func (a *Agent) beginSession(ctx context.Context) (context.Context, context.CancelFunc, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, nil, errors.New("remote agent is closed")
	}
	if a.active {
		return nil, nil, errors.New("remote agent is already running")
	}
	if a.cfgErr != nil {
		return nil, nil, fmt.Errorf("load remote agent config: %w", a.cfgErr)
	}
	sessCtx, cancel := context.WithCancel(ctx)
	a.active = true
	a.cancel = cancel
	return sessCtx, cancel, nil
}

func (a *Agent) endSession() {
	a.mu.Lock()
	a.active = false
	a.cancel = nil
	a.mu.Unlock()
}

func (a *Agent) setLastError(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	a.mu.Lock()
	changed := a.status.LastError != msg
	a.status.LastError = msg
	a.mu.Unlock()
	if changed {
		a.emitChange()
	}
}

func (a *Agent) attachConnected(p *peerConn, host Computer, cfg AgentConfig) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("remote agent is closed")
	}
	old := a.peer
	a.peer = p
	a.cfg = cfg
	a.hasCfg = true
	host.Connected = true
	a.status.Paired = true
	a.status.Connected = true
	a.status.ComputerID = cfg.ComputerID
	a.status.ServerURL = cfg.ServerURL
	a.status.Peers = []Computer{host}
	a.status.LastError = ""
	a.mu.Unlock()
	if old != nil && old != p {
		old.close()
	}
	a.emitChange()
	return nil
}

func (a *Agent) detachPeer(p *peerConn) {
	a.mu.Lock()
	if a.peer != p {
		a.mu.Unlock()
		return
	}
	a.peer = nil
	a.status.Connected = false
	a.status.Peers = nil
	a.mu.Unlock()
	a.emitChange()
}

func (a *Agent) handlePeerClosed(p *peerConn) {
	a.detachPeer(p)
}

func (a *Agent) resolvePairingInput(ctx context.Context, input string) (serverURL, code string, err error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return "", "", errors.New("pairing code is required")
	}
	if addr, c, ok := ParsePairingCode(trimmed); ok {
		return normalizeServerURL(addr), NormalizePairingCode(c), nil
	}
	if normalized := NormalizePairingCode(trimmed); normalized != "" {
		url, derr := DiscoverPairingHost(ctx, normalized, DiscoveryTimeout, DiscoveryPort)
		if derr != nil {
			return "", "", fmt.Errorf("discover pairing host: %w", derr)
		}
		if strings.TrimSpace(url) == "" {
			return "", "", fmt.Errorf("no pairing host found for code %s", normalized)
		}
		return normalizeServerURL(url), normalized, nil
	}
	return "", "", errors.New("invalid pairing input: expected address#XXXXXX-XX or a pairing code")
}

type offerAuth struct {
	code  string
	token string
}

type agentConnectResult struct {
	peer       *peerConn
	host       Computer
	computerID string
	token      string
}

func (a *Agent) connect(ctx context.Context, serverURL string, auth offerAuth) (*agentConnectResult, error) {
	pc, err := newPeerConnection(a.stun)
	if err != nil {
		return nil, fmt.Errorf("create peer connection: %w", err)
	}
	ordered := true
	dc, err := pc.CreateDataChannel(dataChannelLabel, &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create data channel: %w", err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create offer: %w", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("set local description: %w", err)
	}
	waitForICEGathering(pc, iceGatherTimeout)
	local := pc.LocalDescription()
	if local == nil || strings.TrimSpace(local.SDP) == "" {
		_ = pc.Close()
		return nil, errors.New("missing local offer sdp")
	}

	req := offerRequest{
		Code:     auth.code,
		Token:    auth.token,
		Type:     "offer",
		SDP:      local.SDP,
		Computer: computerFromInfo(a.opts.Info),
	}
	resp, err := postOffer(ctx, a.client, serverURL, req)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	if resp.Type != "answer" || strings.TrimSpace(resp.SDP) == "" {
		_ = pc.Close()
		return nil, errors.New("pairing host returned an invalid answer")
	}
	if strings.TrimSpace(resp.ComputerID) == "" || strings.TrimSpace(resp.Token) == "" {
		_ = pc.Close()
		return nil, errors.New("pairing host returned an incomplete pairing response")
	}

	host := computerFromDescriptor(resp.Host)
	p := newPeerConn(pc, dc, a.opts.Info.CWD, a.executor, a.toolTimeout,
		func(p *peerConn, msg rpcMessage) { a.deliverControl(p, msg) },
		nil, func(p *peerConn) {
			a.handlePeerClosed(p)
		})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateFailed,
			webrtc.PeerConnectionStateClosed,
			webrtc.PeerConnectionStateDisconnected:
			p.close()
		}
	})
	answer := webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: resp.SDP}
	if err := pc.SetRemoteDescription(answer); err != nil {
		p.close()
		return nil, fmt.Errorf("set remote answer: %w", err)
	}

	timer := time.NewTimer(dataChannelOpenWait)
	defer timer.Stop()
	select {
	case <-p.opened:
	case <-p.closed:
		return nil, errors.New("remote connection closed before data channel opened")
	case <-ctx.Done():
		p.close()
		return nil, ctx.Err()
	case <-a.closedCh:
		p.close()
		return nil, errors.New("remote agent is closed")
	case <-timer.C:
		p.close()
		return nil, errors.New("timed out waiting for remote data channel")
	}
	return &agentConnectResult{
		peer:       p,
		host:       host,
		computerID: strings.TrimSpace(resp.ComputerID),
		token:      strings.TrimSpace(resp.Token),
	}, nil
}

// Pair resolves pairingInput (address#code or a bare code discovered over
// UDP), performs WebRTC pairing, persists the agent config, and serves the
// connection until ctx is done or Close is called. It returns the saved config
// once the session ends, or an error if pairing fails.
func (a *Agent) Pair(ctx context.Context, pairingInput string) (AgentConfig, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(a.opts.ConfigFile) != "" {
		if _, err := LoadAgentConfig(a.opts.ConfigFile); err != nil {
			a.mu.Lock()
			a.cfgErr = err
			a.mu.Unlock()
			a.setLastError(err)
			return AgentConfig{}, fmt.Errorf("load remote agent config: %w", err)
		}
	}
	sessCtx, cancel, err := a.beginSession(ctx)
	if err != nil {
		return AgentConfig{}, err
	}
	defer func() {
		cancel()
		a.endSession()
	}()

	serverURL, code, err := a.resolvePairingInput(sessCtx, pairingInput)
	if err != nil {
		a.setLastError(err)
		return AgentConfig{}, err
	}
	res, err := a.connect(sessCtx, serverURL, offerAuth{code: code})
	if err != nil {
		if a.isClosed() {
			err = errors.New("remote agent is closed")
		}
		a.setLastError(err)
		return AgentConfig{}, err
	}
	cfg := AgentConfig{
		ServerURL:  normalizeServerURL(serverURL),
		ComputerID: res.computerID,
		Token:      res.token,
		Name:       strings.TrimSpace(a.opts.Info.Name),
	}
	if strings.TrimSpace(cfg.ServerURL) == "" || strings.TrimSpace(cfg.ComputerID) == "" || strings.TrimSpace(cfg.Token) == "" {
		res.peer.close()
		err := errors.New("pairing host returned an incomplete pairing response")
		a.setLastError(err)
		return AgentConfig{}, err
	}
	if a.opts.ConfigFile != "" {
		if err := SaveAgentConfig(a.opts.ConfigFile, cfg); err != nil {
			res.peer.close()
			a.setLastError(err)
			return AgentConfig{}, fmt.Errorf("save agent config: %w", err)
		}
	}
	if err := a.attachConnected(res.peer, res.host, cfg); err != nil {
		res.peer.close()
		a.setLastError(err)
		return AgentConfig{}, err
	}
	a.logf("paired with %s as %s", cfg.ServerURL, cfg.ComputerID)

	select {
	case <-sessCtx.Done():
	case <-a.closedCh:
	case <-res.peer.closed:
	}
	a.detachPeer(res.peer)
	res.peer.close()
	return cfg, nil
}

// Run loads the saved config and reconnects with its token until ctx is done
// or Close is called. It returns an error when no saved config exists or the
// existing config file is corrupt.
func (a *Agent) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(a.opts.ConfigFile) != "" {
		loaded, err := LoadAgentConfig(a.opts.ConfigFile)
		if err != nil {
			a.mu.Lock()
			a.cfgErr = err
			a.mu.Unlock()
			return fmt.Errorf("load remote agent config: %w", err)
		}
		if loaded != nil {
			a.mu.Lock()
			a.cfg = *loaded
			a.hasCfg = true
			a.cfgErr = nil
			a.status.Paired = true
			a.status.ComputerID = loaded.ComputerID
			a.status.ServerURL = loaded.ServerURL
			a.mu.Unlock()
		}
	}
	a.mu.Lock()
	cfg := a.cfg
	hasCfg := a.hasCfg
	cfgErr := a.cfgErr
	a.mu.Unlock()
	if cfgErr != nil {
		return fmt.Errorf("load remote agent config: %w", cfgErr)
	}
	if !hasCfg {
		return errors.New("no saved remote agent config")
	}
	if strings.TrimSpace(cfg.ServerURL) == "" || strings.TrimSpace(cfg.Token) == "" || strings.TrimSpace(cfg.ComputerID) == "" {
		return errors.New("saved remote agent config is incomplete")
	}
	sessCtx, cancel, err := a.beginSession(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cancel()
		a.endSession()
	}()

	serverURL := normalizeServerURL(cfg.ServerURL)
	backoff := 500 * time.Millisecond
	for {
		if sessCtx.Err() != nil || a.isClosed() {
			return nil
		}
		res, err := a.connect(sessCtx, serverURL, offerAuth{token: cfg.Token})
		if err != nil {
			if sessCtx.Err() != nil || a.isClosed() {
				return nil
			}
			a.logf("remote reconnect failed: %v", err)
			a.setLastError(err)
			if !sleepCtx(sessCtx, a.closedCh, backoff) {
				return nil
			}
			backoff *= 2
			if backoff > 5*time.Second {
				backoff = 5 * time.Second
			}
			continue
		}
		backoff = 500 * time.Millisecond
		updated := cfg
		updated.ServerURL = serverURL
		if res.computerID != "" {
			updated.ComputerID = res.computerID
		}
		if res.token != "" {
			updated.Token = res.token
		}
		if err := a.attachConnected(res.peer, res.host, updated); err != nil {
			res.peer.close()
			if a.isClosed() {
				return nil
			}
			return err
		}
		if updated != cfg {
			cfg = updated
			if a.opts.ConfigFile != "" {
				if err := SaveAgentConfig(a.opts.ConfigFile, cfg); err != nil {
					a.logf("save agent config: %v", err)
				}
			}
		}
		a.logf("reconnected to %s", serverURL)

		select {
		case <-sessCtx.Done():
		case <-a.closedCh:
		case <-res.peer.closed:
		}
		a.detachPeer(res.peer)
		res.peer.close()
		if sessCtx.Err() != nil || a.isClosed() {
			return nil
		}
		a.logf("remote connection lost, retrying")
		if !sleepCtx(sessCtx, a.closedCh, 500*time.Millisecond) {
			return nil
		}
	}
}

// Close stops any active session and closes the current connection. It is
// idempotent.
func (a *Agent) Close() error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		cancel := a.cancel
		p := a.peer
		a.mu.Unlock()
		close(a.closedCh)
		if cancel != nil {
			cancel()
		}
		if p != nil {
			p.close()
		}
	})
	return nil
}

// CallTool invokes a tool on the connected host. computer may be empty when
// exactly one peer (the host) is connected.
func (a *Agent) CallTool(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	a.mu.Lock()
	p := a.peer
	var peers []connectedPeer
	if p != nil && a.status.Connected {
		for _, c := range a.status.Peers {
			peers = append(peers, connectedPeer{comp: c, peer: p})
		}
	}
	a.mu.Unlock()
	selected, err := selectPeer(peers, computer)
	if err != nil {
		return toolresult.ToolResult{}, err
	}
	return selected.callTool(ctx, toolName, params)
}

// RemoteComputers implements tool.RemoteRouter for the connected host.
func (a *Agent) RemoteComputers() []tool.RemoteComputer {
	comps := a.Computers()
	out := make([]tool.RemoteComputer, 0, len(comps))
	for _, c := range comps {
		out = append(out, tool.RemoteComputer{
			ID:       c.ID,
			Name:     c.Name,
			Platform: c.Platform,
			CWD:      c.CWD,
		})
	}
	return out
}

// RemoteCall implements tool.RemoteRouter.
func (a *Agent) RemoteCall(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	return a.CallTool(ctx, computer, toolName, params)
}

func sleepCtx(ctx context.Context, closed <-chan struct{}, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	case <-closed:
		return false
	}
}
