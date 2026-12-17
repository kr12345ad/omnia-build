package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

// StunServers are the public Google STUN servers used for direct P2P NAT
// traversal. No TURN/relay is configured.
var StunServers = []string{
	"stun:stun.l.google.com:19302",
	"stun:stun1.l.google.com:19302",
	"stun:stun2.l.google.com:19302",
	"stun:stun3.l.google.com:19302",
	"stun:stun4.l.google.com:19302",
}

func copyStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// resolveStunServers applies the nil = package default, non-nil = replace
// convention (an explicit empty slice disables STUN for tests).
func resolveStunServers(configured []string) []string {
	if configured == nil {
		return copyStrings(StunServers)
	}
	return copyStrings(configured)
}

func newPeerConnection(stun []string) (*webrtc.PeerConnection, error) {
	var se webrtc.SettingEngine
	// Include loopback host candidates so same-machine/LAN-less tests connect
	// when STUN is disabled.
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	cfg := webrtc.Configuration{}
	if len(stun) > 0 {
		cfg.ICEServers = []webrtc.ICEServer{{URLs: copyStrings(stun)}}
	}
	return api.NewPeerConnection(cfg)
}

// waitForICEGathering waits until ICE gathering completes or timeout elapses.
// On timeout the caller proceeds with the current local description (host
// candidates are usually already present), keeping offline LAN pairing usable.
func waitForICEGathering(pc *webrtc.PeerConnection, timeout time.Duration) {
	if pc == nil || pc.ICEGatheringState() == webrtc.ICEGatheringStateComplete {
		return
	}
	done := make(chan struct{})
	var once sync.Once
	pc.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) {
		if state == webrtc.ICEGatheringStateComplete {
			once.Do(func() { close(done) })
		}
	})
	if pc.ICEGatheringState() == webrtc.ICEGatheringStateComplete {
		once.Do(func() { close(done) })
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

type hostDescriptor struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
	CWD          string `json:"cwd"`
	Version      string `json:"version"`
}

func descriptorFromInfo(info LocalInfo) hostDescriptor {
	return hostDescriptor{
		ID:           "host",
		Name:         strings.TrimSpace(info.Name),
		Platform:     strings.TrimSpace(info.Platform),
		Architecture: strings.TrimSpace(info.Architecture),
		CWD:          strings.TrimSpace(info.CWD),
		Version:      strings.TrimSpace(info.Version),
	}
}

func computerFromInfo(info LocalInfo) Computer {
	return Computer{
		Name:         strings.TrimSpace(info.Name),
		Platform:     strings.TrimSpace(info.Platform),
		Architecture: strings.TrimSpace(info.Architecture),
		CWD:          strings.TrimSpace(info.CWD),
		Version:      strings.TrimSpace(info.Version),
	}
}

func computerFromDescriptor(d hostDescriptor) Computer {
	id := strings.TrimSpace(d.ID)
	if id == "" {
		id = "host"
	}
	return Computer{
		ID:           id,
		Name:         strings.TrimSpace(d.Name),
		Platform:     strings.TrimSpace(d.Platform),
		Architecture: strings.TrimSpace(d.Architecture),
		CWD:          strings.TrimSpace(d.CWD),
		Version:      strings.TrimSpace(d.Version),
	}
}

type offerRequest struct {
	Code     string   `json:"code,omitempty"`
	Token    string   `json:"token,omitempty"`
	Type     string   `json:"type"`
	SDP      string   `json:"sdp"`
	Computer Computer `json:"computer"`
}

type offerResponse struct {
	OK         bool           `json:"ok"`
	Type       string         `json:"type"`
	SDP        string         `json:"sdp"`
	ComputerID string         `json:"computerId"`
	Token      string         `json:"token"`
	Host       hostDescriptor `json:"host"`
	Error      string         `json:"error,omitempty"`
	Code       string         `json:"code,omitempty"`
}

type errorResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// PairingError is returned by the agent when the signaling host rejects an
// offer with a structured error code (for example pairing_expired).
type PairingError struct {
	Status  int
	Code    string
	Message string
}

func (e *PairingError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

func normalizeServerURL(raw string) string {
	value := strings.TrimSpace(raw)
	value = strings.TrimRight(value, "/")
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	return value
}

func postOffer(ctx context.Context, client *http.Client, serverURL string, req offerRequest) (*offerResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode pairing offer: %w", err)
	}
	endpoint := strings.TrimRight(normalizeServerURL(serverURL), "/") + "/offer"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create pairing request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("contact pairing host: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read pairing response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr errorResponse
		if json.Unmarshal(data, &apiErr) == nil && apiErr.Error != "" {
			if apiErr.Code != "" {
				return nil, &PairingError{Status: resp.StatusCode, Code: apiErr.Code, Message: apiErr.Error}
			}
			return nil, fmt.Errorf("pairing host error (%d): %s", resp.StatusCode, apiErr.Error)
		}
		return nil, fmt.Errorf("pairing host error: HTTP %d", resp.StatusCode)
	}
	var out offerResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode pairing response: %w", err)
	}
	if !out.OK {
		if out.Error == "" {
			return nil, errors.New("pairing host rejected the offer")
		}
		return nil, errors.New(out.Error)
	}
	return &out, nil
}
