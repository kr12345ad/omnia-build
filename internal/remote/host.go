package remote

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/pion/webrtc/v4"
)

// HostOptions configures a Host signaling server and WebRTC answerer. The
// host is the headless side used by `omnia serve`.
type HostOptions struct {
	Info          LocalInfo
	Bind          string        // default "0.0.0.0"
	Port          int           // 0 = ephemeral
	DiscoveryPort int           // 0 = DiscoveryPort default; -1 disables UDP discovery
	PairingsFile  string        // empty disables persistence (in-memory)
	PairedFile    string        // empty disables persistence (in-memory)
	StunServers   []string      // nil = package StunServers (Google); non-nil replaces (empty slice = no STUN, for tests)
	ToolTimeout   time.Duration // 0 = 5 minutes
	Executor      ToolExecutor  // nil = DefaultToolExecutor
	Control       ControlHandlers
	OnChange      func([]Computer)
	Log           func(string) // optional diagnostic logger
}

type hostEntry struct {
	rec       PairedComputer
	peer      *peerConn
	connected bool
}

// Host runs the LAN signaling HTTP server, accepts pairing offers, and
// maintains paired computers with WebRTC data channels.
type Host struct {
	info        LocalInfo
	stun        []string
	toolTimeout time.Duration
	executor    ToolExecutor
	control     ControlHandlers
	onChange    func([]Computer)
	log         func(string)
	pairings    *PairingManager
	pairedFile  string

	httpServer *http.Server
	listener   net.Listener
	url        string
	discovery  DiscoveryHost

	mu         sync.Mutex
	closed     bool
	entries    map[string]*hostEntry
	pendingPCs map[*webrtc.PeerConnection]struct{}
}

var errUnknownPairedToken = errors.New("unknown paired token")

// StartHost starts the signaling server, loads persisted paired computers,
// and begins LAN discovery unless disabled.
func StartHost(opts HostOptions) (*Host, error) {
	bind := strings.TrimSpace(opts.Bind)
	if bind == "" {
		bind = "0.0.0.0"
	}
	if opts.Port < 0 || opts.Port > 65535 {
		return nil, fmt.Errorf("invalid port %d", opts.Port)
	}
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = defaultToolTimeout
	}
	if opts.Executor == nil {
		opts.Executor = DefaultToolExecutor
	}
	stun := resolveStunServers(opts.StunServers)

	var records []PairedComputer
	if opts.PairedFile != "" {
		var err error
		records, err = loadPairedFile(opts.PairedFile)
		if err != nil {
			return nil, err
		}
	}

	h := &Host{
		info:        opts.Info,
		stun:        stun,
		toolTimeout: opts.ToolTimeout,
		executor:    opts.Executor,
		control:     opts.Control,
		onChange:    opts.OnChange,
		log:         opts.Log,
		pairings:    NewPairingManager(PairingManagerOptions{File: opts.PairingsFile}),
		pairedFile:  opts.PairedFile,
		entries:     make(map[string]*hostEntry),
		pendingPCs:  make(map[*webrtc.PeerConnection]struct{}),
	}
	for _, rec := range records {
		if strings.TrimSpace(rec.ID) == "" {
			continue
		}
		rec.Computer.Connected = false
		h.entries[rec.ID] = &hostEntry{rec: rec}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(opts.Port)))
	if err != nil {
		return nil, fmt.Errorf("listen signaling server: %w", err)
	}
	h.listener = ln
	port := ln.Addr().(*net.TCPAddr).Port
	h.url = "http://" + net.JoinHostPort(advertisedHost(bind), strconv.Itoa(port))

	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/offer", h.handleOffer)
	h.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if opts.DiscoveryPort != -1 {
		discoveryPort := opts.DiscoveryPort
		if discoveryPort <= 0 {
			discoveryPort = DiscoveryPort
		}
		// Discovery is best effort: if the UDP port is busy, pairing still
		// works via an explicit address#code value.
		if d, derr := StartPairingDiscovery(discoveryPort, h.lookupPairing); derr == nil {
			h.discovery = d
		} else {
			h.logf("pairing discovery unavailable on udp/%d: %v", discoveryPort, derr)
		}
	}

	go func() {
		if err := h.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			// Serve ended unexpectedly; Close will clean up.
		}
	}()
	return h, nil
}

func advertisedHost(bind string) string {
	b := strings.TrimSpace(bind)
	if b != "" && b != "0.0.0.0" && b != "::" && b != "[::]" {
		return b
	}
	if ip := detectLANIPv4(); ip != "" {
		return ip
	}
	return "127.0.0.1"
}

func detectLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4.IsPrivate() {
				return ip4.String()
			}
			if fallback == "" {
				fallback = ip4.String()
			}
		}
	}
	return fallback
}

func (h *Host) logf(format string, args ...any) {
	if h.log != nil {
		h.log(fmt.Sprintf(format, args...))
	}
}

// URL returns the signaling HTTP base URL reachable from the LAN (with a
// 127.0.0.1 fallback).
func (h *Host) URL() string {
	return h.url
}

// Close shuts down the signaling server, discovery responder, and all peer
// connections. It is idempotent.
func (h *Host) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	hadConnected := false
	var peers []*peerConn
	for _, e := range h.entries {
		if e.connected {
			hadConnected = true
		}
		if e.peer != nil {
			peers = append(peers, e.peer)
			e.peer = nil
			e.connected = false
		}
	}
	var pending []*webrtc.PeerConnection
	for pc := range h.pendingPCs {
		pending = append(pending, pc)
	}
	h.pendingPCs = make(map[*webrtc.PeerConnection]struct{})
	discovery := h.discovery
	h.discovery = nil
	srv := h.httpServer
	h.mu.Unlock()

	if discovery != nil {
		discovery.Close()
	}
	for _, p := range peers {
		p.close()
	}
	for _, pc := range pending {
		_ = pc.Close()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if hadConnected && h.onChange != nil {
		h.onChange([]Computer{})
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, message, code string) {
	writeJSON(w, status, errorResponse{OK: false, Error: message, Code: code})
}

type healthResponse struct {
	OK   bool   `json:"ok"`
	Name string `json:"name"`
}

func (h *Host) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, healthResponse{OK: true, Name: "omnia-remote"})
}

func computerFromOffer(c Computer, id string) Computer {
	return Computer{
		ID:           id,
		Name:         strings.TrimSpace(c.Name),
		Platform:     strings.TrimSpace(c.Platform),
		Architecture: strings.TrimSpace(c.Architecture),
		CWD:          strings.TrimSpace(c.CWD),
		Version:      strings.TrimSpace(c.Version),
		Connected:    false,
	}
}

func (h *Host) newComputerIDLocked() string {
	for {
		id := "remote-" + randomHex(8)
		if _, exists := h.entries[id]; !exists {
			return id
		}
	}
}

func (h *Host) findByTokenLocked(token string) *hostEntry {
	var match *hostEntry
	want := []byte(token)
	for _, entry := range h.entries {
		got := []byte(entry.rec.Token)
		if len(got) == len(want) && subtle.ConstantTimeCompare(got, want) == 1 {
			match = entry
		}
	}
	return match
}

func (h *Host) handleOffer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed", "")
		return
	}
	var req offerRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body", "")
		return
	}
	if req.Type != "offer" {
		writeJSONError(w, http.StatusBadRequest, "expected offer type", "")
		return
	}
	if strings.TrimSpace(req.SDP) == "" {
		writeJSONError(w, http.StatusBadRequest, "missing sdp", "")
		return
	}

	var rec PairedComputer
	existing := false
	token := strings.TrimSpace(req.Token)
	code := strings.TrimSpace(req.Code)
	switch {
	case token != "":
		h.mu.Lock()
		entry := h.findByTokenLocked(token)
		if entry != nil {
			rec = entry.rec
			existing = true
		}
		h.mu.Unlock()
		if entry == nil {
			writeJSONError(w, http.StatusUnauthorized, "invalid or unknown token", "invalid_token")
			return
		}
		rec.Computer.Name = strings.TrimSpace(req.Computer.Name)
		rec.Computer.Platform = strings.TrimSpace(req.Computer.Platform)
		rec.Computer.Architecture = strings.TrimSpace(req.Computer.Architecture)
		rec.Computer.CWD = strings.TrimSpace(req.Computer.CWD)
		rec.Computer.Version = strings.TrimSpace(req.Computer.Version)
		rec.Computer.Connected = false
	case code != "":
		switch h.pairings.Status(code) {
		case "valid":
		case "expired":
			writeJSONError(w, http.StatusGone, "pairing code expired", "pairing_expired")
			return
		default:
			writeJSONError(w, http.StatusNotFound, "pairing code not found", "pairing_not_found")
			return
		}
		if _, ok := h.pairings.Claim(code); !ok {
			switch h.pairings.Status(code) {
			case "expired":
				writeJSONError(w, http.StatusGone, "pairing code expired", "pairing_expired")
			default:
				writeJSONError(w, http.StatusNotFound, "pairing code not found", "pairing_not_found")
			}
			return
		}
		h.mu.Lock()
		id := h.newComputerIDLocked()
		h.mu.Unlock()
		rec = PairedComputer{
			Computer: computerFromOffer(req.Computer, id),
			Token:    randomHex(32),
			PairedAt: time.Now().UnixMilli(),
		}
	default:
		writeJSONError(w, http.StatusUnauthorized, "pairing code or token required", "unauthorized")
		return
	}

	pc, err := newPeerConnection(h.stun)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error(), "webrtc_failed")
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = pc.Close()
		writeJSONError(w, http.StatusServiceUnavailable, "host is closed", "")
		return
	}
	h.pendingPCs[pc] = struct{}{}
	h.mu.Unlock()

	success := false
	defer func() {
		if !success {
			h.untrackPendingPC(pc)
			_ = pc.Close()
		}
	}()

	entryID := rec.ID
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateFailed,
			webrtc.PeerConnectionStateClosed,
			webrtc.PeerConnectionStateDisconnected:
			h.handlePCState(pc)
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != dataChannelLabel {
			_ = dc.Close()
			return
		}
		h.attachDataChannel(entryID, pc, dc)
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: req.SDP}); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid offer sdp: "+err.Error(), "invalid_sdp")
		return
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "create answer: "+err.Error(), "webrtc_failed")
		return
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "set local description: "+err.Error(), "webrtc_failed")
		return
	}
	waitForICEGathering(pc, iceGatherTimeout)
	local := pc.LocalDescription()
	if local == nil || strings.TrimSpace(local.SDP) == "" {
		writeJSONError(w, http.StatusInternalServerError, "missing local answer sdp", "webrtc_failed")
		return
	}

	_, oldWasConnected, err := h.commitOffer(rec, existing)
	if err != nil {
		if errors.Is(err, errUnknownPairedToken) {
			writeJSONError(w, http.StatusUnauthorized, "invalid or unknown token", "invalid_token")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "persist pairing: "+err.Error(), "persist_failed")
		return
	}
	if oldWasConnected {
		h.notifyChange()
	}
	success = true
	writeJSON(w, http.StatusOK, offerResponse{
		OK:         true,
		Type:       "answer",
		SDP:        local.SDP,
		ComputerID: rec.ID,
		Token:      rec.Token,
		Host:       descriptorFromInfo(h.info),
	})
}

func (h *Host) untrackPendingPC(pc *webrtc.PeerConnection) {
	h.mu.Lock()
	delete(h.pendingPCs, pc)
	h.mu.Unlock()
}

func (h *Host) handlePCState(pc *webrtc.PeerConnection) {
	h.mu.Lock()
	_, pending := h.pendingPCs[pc]
	if pending {
		delete(h.pendingPCs, pc)
	}
	var target *peerConn
	for _, e := range h.entries {
		if e.peer != nil && e.peer.pc == pc {
			target = e.peer
			break
		}
	}
	h.mu.Unlock()
	if target != nil {
		target.close()
		return
	}
	if pending {
		_ = pc.Close()
	}
}

func (h *Host) attachDataChannel(entryID string, pc *webrtc.PeerConnection, dc *webrtc.DataChannel) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = dc.Close()
		_ = pc.Close()
		return
	}
	entry := h.entries[entryID]
	if entry == nil {
		h.mu.Unlock()
		_ = dc.Close()
		_ = pc.Close()
		return
	}
	delete(h.pendingPCs, pc)
	old := entry.peer
	oldWasConnected := entry.connected
	entry.connected = false
	p := newPeerConn(pc, dc, h.info.CWD, h.executor, h.toolTimeout,
		func(p *peerConn, msg rpcMessage) { h.deliverControl(entryID, p, msg) },
		func(p *peerConn) { h.handlePeerOpen(entryID, p) },
		func(p *peerConn) { h.handlePeerClose(entryID, p) })
	entry.peer = p
	h.mu.Unlock()

	if old != nil && old != p {
		old.close()
	}
	if oldWasConnected {
		h.notifyChange()
	}
}

func (h *Host) handlePeerOpen(entryID string, p *peerConn) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	entry := h.entries[entryID]
	if entry == nil || entry.peer != p {
		h.mu.Unlock()
		return
	}
	changed := !entry.connected
	entry.connected = true
	h.mu.Unlock()
	if changed {
		h.notifyChange()
	}
}

func (h *Host) handlePeerClose(entryID string, p *peerConn) {
	h.mu.Lock()
	entry := h.entries[entryID]
	if entry == nil || entry.peer != p {
		h.mu.Unlock()
		return
	}
	wasConnected := entry.connected
	entry.peer = nil
	entry.connected = false
	h.mu.Unlock()
	if wasConnected {
		h.notifyChange()
	}
}

func (h *Host) commitOffer(rec PairedComputer, existing bool) (*peerConn, bool, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, false, errors.New("host is closed")
	}
	if existing {
		entry := h.entries[rec.ID]
		if entry == nil {
			h.mu.Unlock()
			return nil, false, errUnknownPairedToken
		}
		entry.rec = rec
		entry.rec.Computer.Connected = false
		if err := h.persistLocked(); err != nil {
			h.mu.Unlock()
			return nil, false, err
		}
		old := entry.peer
		wasConnected := entry.connected
		entry.peer = nil
		entry.connected = false
		h.mu.Unlock()
		if old != nil {
			old.close()
		}
		return nil, wasConnected, nil
	}
	entry := &hostEntry{rec: rec}
	entry.rec.Computer.Connected = false
	h.entries[rec.ID] = entry
	if err := h.persistLocked(); err != nil {
		delete(h.entries, rec.ID)
		h.mu.Unlock()
		return nil, false, err
	}
	h.mu.Unlock()
	return nil, false, nil
}

func (h *Host) persistLocked() error {
	if h.pairedFile == "" {
		return nil
	}
	records := make([]PairedComputer, 0, len(h.entries))
	for _, entry := range h.entries {
		rec := entry.rec
		rec.Computer.Connected = false
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].PairedAt != records[j].PairedAt {
			return records[i].PairedAt < records[j].PairedAt
		}
		return records[i].ID < records[j].ID
	})
	return savePairedFile(h.pairedFile, records)
}

// CreatePairingCode creates a single-use pairing code and returns the offer
// together with the formatted "address#XXXXXX-XX" pairing string.
func (h *Host) CreatePairingCode(name string) (PairingOffer, string, error) {
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return PairingOffer{}, "", errors.New("host is closed")
	}
	offer := h.pairings.Create(name)
	return offer, FormatPairingCode(h.URL(), offer.Code), nil
}

// CancelPairingCode revokes a pending pairing code.
func (h *Host) CancelPairingCode(code string) bool {
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return false
	}
	return h.pairings.Cancel(code)
}

// Pairings lists currently valid pairing offers.
func (h *Host) Pairings() []PairingOffer {
	return h.pairings.List()
}

// Computers returns connected peers only.
func (h *Host) Computers() []Computer {
	return h.connectedComputers()
}

func (h *Host) connectedPeers() []connectedPeer {
	h.mu.Lock()
	defer h.mu.Unlock()
	peers := make([]connectedPeer, 0, len(h.entries))
	for _, entry := range h.entries {
		if !entry.connected || entry.peer == nil {
			continue
		}
		comp := entry.rec.Computer
		comp.Connected = true
		peers = append(peers, connectedPeer{comp: comp, peer: entry.peer})
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].comp.Name != peers[j].comp.Name {
			return peers[i].comp.Name < peers[j].comp.Name
		}
		return peers[i].comp.ID < peers[j].comp.ID
	})
	return peers
}

func (h *Host) connectedComputers() []Computer {
	peers := h.connectedPeers()
	out := make([]Computer, 0, len(peers))
	for _, p := range peers {
		out = append(out, p.comp)
	}
	return out
}

// PairedComputers returns persisted and live paired records with Connected
// reflecting live data-channel state.
func (h *Host) PairedComputers() []Computer {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Computer, 0, len(h.entries))
	for _, entry := range h.entries {
		comp := entry.rec.Computer
		comp.Connected = entry.connected && entry.peer != nil
		out = append(out, comp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Unpair removes a paired computer, closes its live connection, and persists
// the change.
func (h *Host) Unpair(id string) error {
	id = strings.TrimSpace(id)
	h.mu.Lock()
	entry, ok := h.entries[id]
	if !ok {
		h.mu.Unlock()
		return fmt.Errorf("unknown computer: %s", id)
	}
	wasConnected := entry.connected
	old := entry.peer
	entry.peer = nil
	entry.connected = false
	delete(h.entries, id)
	err := h.persistLocked()
	h.mu.Unlock()
	if old != nil {
		old.close()
	}
	if wasConnected {
		h.notifyChange()
	}
	return err
}

// CallTool invokes a tool on a connected paired computer selected by ID or
// case-insensitive name. An empty computer selects the sole connected peer.
func (h *Host) CallTool(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	peers := h.connectedPeers()
	p, err := selectPeer(peers, computer)
	if err != nil {
		return toolresult.ToolResult{}, err
	}
	return p.callTool(ctx, toolName, params)
}

// RemoteComputers implements tool.RemoteRouter for connected peers.
func (h *Host) RemoteComputers() []tool.RemoteComputer {
	peers := h.connectedPeers()
	out := make([]tool.RemoteComputer, 0, len(peers))
	for _, p := range peers {
		out = append(out, tool.RemoteComputer{
			ID:       p.comp.ID,
			Name:     p.comp.Name,
			Platform: p.comp.Platform,
			CWD:      p.comp.CWD,
		})
	}
	return out
}

// RemoteCall implements tool.RemoteRouter.
func (h *Host) RemoteCall(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	return h.CallTool(ctx, computer, toolName, params)
}

func (h *Host) lookupPairing(codeHash string) (string, string, bool) {
	codeHash = strings.ToLower(strings.TrimSpace(codeHash))
	for _, offer := range h.pairings.List() {
		expected := []byte(PairingCodeHash(offer.Code))
		if len(expected) == len(codeHash) && subtle.ConstantTimeCompare(expected, []byte(codeHash)) == 1 {
			return offer.Code, h.URL(), true
		}
	}
	return "", "", false
}

func (h *Host) notifyChange() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	fn := h.onChange
	h.mu.Unlock()
	if fn == nil {
		return
	}
	fn(h.connectedComputers())
}

type connectedPeer struct {
	comp Computer
	peer *peerConn
}

func selectPeer(peers []connectedPeer, computer string) (*peerConn, error) {
	query := strings.TrimSpace(computer)
	if query == "" {
		if len(peers) == 1 {
			return peers[0].peer, nil
		}
		return nil, errors.New("specify a computer")
	}
	for _, p := range peers {
		if p.comp.ID == query {
			return p.peer, nil
		}
	}
	for _, p := range peers {
		if strings.EqualFold(strings.TrimSpace(p.comp.Name), query) {
			return p.peer, nil
		}
	}
	return nil, fmt.Errorf("computer %q is not connected", query)
}
