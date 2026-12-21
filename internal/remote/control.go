package remote

import (
	"errors"
	"fmt"
	"strings"
)

// Remote-control message values. The same chunked RPC envelope and paired
// token authenticate these messages, so only computers that completed pairing
// can send them.
const (
	PermissionAllow = "allow"
	PermissionDeny  = "deny"

	// PermissionNoteSession asks for a session-scoped allow. The answering side
	// is still only answering a prompt the agent already decided to ask, and a
	// once-only prompt degrades it to a single allow.
	PermissionNoteSession = "session"

	PermissionResolvedAllowed   = "allowed"
	PermissionResolvedDenied    = "denied"
	PermissionResolvedWithdrawn = "withdrawn"

	TurnRunning = "running"
	TurnDone    = "done"
	TurnFailed  = "failed"
)

// PermissionRequest is a pending tool approval offered to paired computers.
// Args is a bounded preview, never the complete tool payload.
type PermissionRequest struct {
	ID      string         `json:"id"`
	Tool    string         `json:"tool"`
	Summary string         `json:"summary,omitempty"`
	Args    map[string]any `json:"args,omitempty"`
	Expires int64          `json:"expires,omitempty"` // unix milliseconds; 0 = no expiry
}

// PermissionResponse answers a PermissionRequest. Unknown or expired IDs are
// ignored by the requester.
type PermissionResponse struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
}

// PermissionResolved clears a remote prompt that is no longer pending. It is
// broadcast when the prompt is answered locally or withdrawn.
type PermissionResolved struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Note     string `json:"note,omitempty"`
}

// TurnStatus reports agent turn state so paired computers can show progress
// and completion.
type TurnStatus struct {
	State   string `json:"state"`
	Summary string `json:"summary,omitempty"`
}

// ControlHandlers receives remote-control messages from paired computers.
// Callbacks run on the peer connection's reader goroutine; callers that touch
// UI state must marshal to their own event loop.
type ControlHandlers struct {
	OnPermissionRequest  func(PermissionRequest)
	OnPermissionResponse func(PermissionResponse)
	OnPermissionResolved func(PermissionResolved)
	OnTurnStatus         func(TurnStatus)
	OnPromptSubmit       func(string)
}

// ControlPeer broadcasts remote-control messages to paired computers. Both
// Host and Agent implement it.
type ControlPeer interface {
	BroadcastPermissionRequest(PermissionRequest) int
	BroadcastPermissionResponse(PermissionResponse) int
	BroadcastPermissionResolved(PermissionResolved) int
	BroadcastTurnStatus(TurnStatus) int
	// SendPromptSubmit delivers a text prompt to the agent computer and
	// returns its display name. It refuses ambiguous multi-peer hosts.
	SendPromptSubmit(text string) (string, error)
}

// dispatchControl validates one control message and invokes its handler.
// Malformed messages are dropped rather than surfaced to the UI.
func dispatchControl(control ControlHandlers, msg rpcMessage) {
	switch msg.Type {
	case rpcTypePermissionRequest:
		req := PermissionRequest{
			ID:      strings.TrimSpace(msg.ID),
			Tool:    strings.TrimSpace(msg.Tool),
			Summary: strings.TrimSpace(msg.Summary),
			Args:    msg.Args,
			Expires: msg.Expires,
		}
		if req.ID == "" || control.OnPermissionRequest == nil {
			return
		}
		control.OnPermissionRequest(req)
	case rpcTypePermissionResponse:
		resp := PermissionResponse{
			ID:       strings.TrimSpace(msg.ID),
			Decision: strings.ToLower(strings.TrimSpace(msg.Decision)),
			Note:     strings.TrimSpace(msg.Note),
		}
		if resp.ID == "" || (resp.Decision != PermissionAllow && resp.Decision != PermissionDeny) || control.OnPermissionResponse == nil {
			return
		}
		control.OnPermissionResponse(resp)
	case rpcTypePermissionResolved:
		res := PermissionResolved{
			ID:       strings.TrimSpace(msg.ID),
			Decision: strings.ToLower(strings.TrimSpace(msg.Decision)),
			Note:     strings.TrimSpace(msg.Note),
		}
		if res.ID == "" || control.OnPermissionResolved == nil {
			return
		}
		control.OnPermissionResolved(res)
	case rpcTypeTurnStatus:
		status := TurnStatus{
			State:   strings.ToLower(strings.TrimSpace(msg.State)),
			Summary: strings.TrimSpace(msg.Summary),
		}
		switch status.State {
		case TurnRunning, TurnDone, TurnFailed:
		default:
			return
		}
		if control.OnTurnStatus == nil {
			return
		}
		control.OnTurnStatus(status)
	case rpcTypePromptSubmit:
		text := strings.TrimSpace(msg.Text)
		if text == "" || control.OnPromptSubmit == nil {
			return
		}
		control.OnPromptSubmit(text)
	}
}

func broadcastToPeer(p *peerConn, send func(*peerConn) error) int {
	if p == nil {
		return 0
	}
	if err := send(p); err != nil {
		return 0
	}
	return 1
}

func peerLabel(c Computer) string {
	if name := strings.TrimSpace(c.Name); name != "" {
		return name
	}
	return c.ID
}

func peerNames(peers []connectedPeer) string {
	names := make([]string, 0, len(peers))
	for _, peer := range peers {
		names = append(names, peerLabel(peer.comp))
	}
	return strings.Join(names, ", ")
}

func broadcastToPeers(peers []connectedPeer, send func(*peerConn) error) int {
	sent := 0
	for _, peer := range peers {
		sent += broadcastToPeer(peer.peer, send)
	}
	return sent
}

// BroadcastPermissionRequest offers a pending approval to every connected
// paired computer and returns how many received it.
func (h *Host) BroadcastPermissionRequest(req PermissionRequest) int {
	if strings.TrimSpace(req.ID) == "" {
		return 0
	}
	return broadcastToPeers(h.connectedPeers(), func(p *peerConn) error {
		return p.sendPermissionRequest(req)
	})
}

// BroadcastPermissionResponse answers a remote approval request.
func (h *Host) BroadcastPermissionResponse(resp PermissionResponse) int {
	if strings.TrimSpace(resp.ID) == "" {
		return 0
	}
	return broadcastToPeers(h.connectedPeers(), func(p *peerConn) error {
		return p.sendPermissionResponse(resp)
	})
}

// BroadcastPermissionResolved clears a remote approval prompt.
func (h *Host) BroadcastPermissionResolved(res PermissionResolved) int {
	if strings.TrimSpace(res.ID) == "" {
		return 0
	}
	return broadcastToPeers(h.connectedPeers(), func(p *peerConn) error {
		return p.sendPermissionResolved(res)
	})
}

// BroadcastTurnStatus reports turn state to every connected paired computer.
func (h *Host) BroadcastTurnStatus(status TurnStatus) int {
	return broadcastToPeers(h.connectedPeers(), func(p *peerConn) error {
		return p.sendTurnStatus(status)
	})
}

// SendPromptSubmit sends a text prompt to the sole connected paired computer.
// It refuses when none or several are connected so one typed prompt can never
// run on multiple agents. The prompt is a text path only, never a tool call.
func (h *Host) SendPromptSubmit(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("prompt is empty")
	}
	peers := h.connectedPeers()
	if len(peers) == 0 {
		return "", errors.New("no paired computer is connected")
	}
	if len(peers) > 1 {
		return "", fmt.Errorf("several paired computers are connected (%s); unpair all but one to send prompts", peerNames(peers))
	}
	if err := peers[0].peer.sendPromptSubmit(text); err != nil {
		return "", err
	}
	return peerLabel(peers[0].comp), nil
}

func (a *Agent) controlPeer() *peerConn {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || !a.status.Connected {
		return nil
	}
	return a.peer
}

// BroadcastPermissionRequest offers a pending approval to the connected host.
func (a *Agent) BroadcastPermissionRequest(req PermissionRequest) int {
	if strings.TrimSpace(req.ID) == "" {
		return 0
	}
	return broadcastToPeer(a.controlPeer(), func(p *peerConn) error {
		return p.sendPermissionRequest(req)
	})
}

// BroadcastPermissionResponse answers a remote approval request.
func (a *Agent) BroadcastPermissionResponse(resp PermissionResponse) int {
	if strings.TrimSpace(resp.ID) == "" {
		return 0
	}
	return broadcastToPeer(a.controlPeer(), func(p *peerConn) error {
		return p.sendPermissionResponse(resp)
	})
}

// BroadcastPermissionResolved clears a remote approval prompt.
func (a *Agent) BroadcastPermissionResolved(res PermissionResolved) int {
	if strings.TrimSpace(res.ID) == "" {
		return 0
	}
	return broadcastToPeer(a.controlPeer(), func(p *peerConn) error {
		return p.sendPermissionResolved(res)
	})
}

// BroadcastTurnStatus reports turn state to the connected host.
func (a *Agent) BroadcastTurnStatus(status TurnStatus) int {
	return broadcastToPeer(a.controlPeer(), func(p *peerConn) error {
		return p.sendTurnStatus(status)
	})
}

// SendPromptSubmit sends a text prompt to the connected host and returns its
// display name. It is a text path only, never a tool call.
func (a *Agent) SendPromptSubmit(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("prompt is empty")
	}
	a.mu.Lock()
	p := a.peer
	connected := !a.closed && a.status.Connected && p != nil
	label := ""
	if len(a.status.Peers) > 0 {
		label = peerLabel(a.status.Peers[0])
	}
	a.mu.Unlock()
	if !connected {
		return "", errors.New("not connected to a paired computer")
	}
	if err := p.sendPromptSubmit(text); err != nil {
		return "", err
	}
	return label, nil
}

func (h *Host) deliverControl(entryID string, p *peerConn, msg rpcMessage) {
	h.mu.Lock()
	entry := h.entries[entryID]
	valid := !h.closed && entry != nil && entry.peer == p && entry.connected
	h.mu.Unlock()
	if !valid {
		h.logf("ignoring remote control message from unpaired computer %s", entryID)
		return
	}
	dispatchControl(h.control, msg)
}

func (a *Agent) deliverControl(p *peerConn, msg rpcMessage) {
	a.mu.Lock()
	valid := !a.closed && a.peer == p && a.status.Connected
	a.mu.Unlock()
	if !valid {
		a.logf("ignoring remote control message from unpaired host")
		return
	}
	dispatchControl(a.control, msg)
}
