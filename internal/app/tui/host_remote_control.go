package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/infra/log"
	"github.com/genai-io/san/internal/remote"
	"github.com/genai-io/san/internal/tool/perm"
	"go.uber.org/zap"
)

// remotePermissionTTL bounds how long a paired computer may answer a prompt.
// The local prompt itself keeps waiting; an expired remote answer is ignored.
const remotePermissionTTL = 15 * time.Minute

// remotePendingPermission is one approval offered to paired computers.
type remotePendingPermission struct {
	expires time.Time
	resolve func(remote.PermissionResponse)
}

// remoteControlHandlers wires remote-control messages from paired computers
// into the TUI. Callbacks arrive off the UI goroutine and marshal themselves.
func (h *Host) remoteControlHandlers() remote.ControlHandlers {
	return remote.ControlHandlers{
		OnPermissionRequest:  h.handleRemotePermissionRequest,
		OnPermissionResponse: h.handleRemotePermissionResponse,
		OnPermissionResolved: h.handleRemotePermissionResolved,
		OnTurnStatus:         h.handleRemoteTurnStatus,
		OnPromptSubmit:       h.handleRemotePromptSubmit,
	}
}

// remoteControlPeers returns every paired-computer transport that can carry
// remote-control messages. remoteControlOverride is a test seam.
func (h *Host) remoteControlPeers() []remote.ControlPeer {
	if h.remoteControlOverride != nil {
		return h.remoteControlOverride
	}
	var peers []remote.ControlPeer
	if h.remoteHost != nil {
		peers = append(peers, h.remoteHost)
	}
	if h.remoteAgent != nil {
		peers = append(peers, h.remoteAgent)
	}
	return peers
}

func (h *Host) broadcastRemoteControl(send func(remote.ControlPeer) int) int {
	sent := 0
	for _, peer := range h.remoteControlPeers() {
		sent += send(peer)
	}
	return sent
}

// offerPermissionToRemote broadcasts a pending approval and registers its
// resolver. It returns the remote ID, or "" when no paired computer is
// connected or the request could not be sent.
func (h *Host) offerPermissionToRemote(toolName, summary string, args map[string]any, resolve func(remote.PermissionResponse)) string {
	if resolve == nil || len(h.remoteControlPeers()) == 0 {
		return ""
	}
	h.remotePermSeq++
	id := fmt.Sprintf("perm-%d-%d", time.Now().UnixNano(), h.remotePermSeq)
	expires := time.Now().Add(remotePermissionTTL)
	h.remotePerms[id] = &remotePendingPermission{expires: expires, resolve: resolve}
	req := remote.PermissionRequest{
		ID:      id,
		Tool:    toolName,
		Summary: summary,
		Args:    args,
		Expires: expires.UnixMilli(),
	}
	if sent := h.broadcastRemoteControl(func(p remote.ControlPeer) int { return p.BroadcastPermissionRequest(req) }); sent == 0 {
		delete(h.remotePerms, id)
		return ""
	}
	return id
}

// takeRemotePermission removes a pending remote approval so exactly one
// responder (local key press or paired computer) can act on it.
func (h *Host) takeRemotePermission(id string) *remotePendingPermission {
	if id == "" {
		return nil
	}
	pending := h.remotePerms[id]
	if pending == nil {
		return nil
	}
	delete(h.remotePerms, id)
	return pending
}

func (h *Host) broadcastRemotePermissionResolved(id, decision, note string) {
	if id == "" {
		return
	}
	res := remote.PermissionResolved{ID: id, Decision: decision, Note: note}
	h.broadcastRemoteControl(func(p remote.ControlPeer) int { return p.BroadcastPermissionResolved(res) })
}

// finishRemotePermission clears a prompt answered locally. It is a no-op when
// the prompt was never offered or a paired computer already answered it.
func (h *Host) finishRemotePermission(id, decision, note string) {
	if h.takeRemotePermission(id) == nil {
		return
	}
	h.broadcastRemotePermissionResolved(id, decision, note)
}

// withdrawRemotePermission clears a prompt that can no longer be answered.
func (h *Host) withdrawRemotePermission(id, note string) {
	h.finishRemotePermission(id, remote.PermissionResolvedWithdrawn, note)
}

// handleRemotePermissionResponse receives a paired computer's answer off the
// UI goroutine and applies it on the UI goroutine.
func (h *Host) handleRemotePermissionResponse(resp remote.PermissionResponse) {
	h.engine.Update(func() {
		h.resolveRemotePermission(resp)
	})
}

// resolveRemotePermission applies one remote answer. Unknown, already answered,
// and expired IDs are ignored: a remote decision can only answer a prompt that
// is still pending.
func (h *Host) resolveRemotePermission(resp remote.PermissionResponse) {
	pending := h.takeRemotePermission(resp.ID)
	if pending == nil {
		log.Logger().Debug("ignored remote permission response", zap.String("id", resp.ID))
		return
	}
	if !pending.expires.IsZero() && time.Now().After(pending.expires) {
		log.Logger().Debug("ignored expired remote permission response", zap.String("id", resp.ID))
		h.broadcastRemotePermissionResolved(resp.ID, remote.PermissionResolvedWithdrawn, "expired")
		return
	}
	decision := remote.PermissionResolvedDenied
	if resp.Decision == remote.PermissionAllow {
		decision = remote.PermissionResolvedAllowed
	}
	log.Logger().Debug("remote permission answered",
		zap.String("id", resp.ID), zap.String("decision", resp.Decision), zap.String("note", resp.Note))
	pending.resolve(resp)
	// Tell every other paired computer (and the local prompt's siblings) that
	// this approval is settled.
	h.broadcastRemotePermissionResolved(resp.ID, decision, resp.Note)
}

// broadcastRemoteTurnStatus reports turn state to paired computers so they can
// show progress and notify on completion.
func (h *Host) broadcastRemoteTurnStatus(state, summary string) {
	if len(h.remoteControlPeers()) == 0 {
		return
	}
	status := remote.TurnStatus{State: state, Summary: truncateRunes(strings.TrimSpace(summary), 160)}
	h.broadcastRemoteControl(func(p remote.ControlPeer) int { return p.BroadcastTurnStatus(status) })
}

func (h *Host) handleRemoteTurnStatus(status remote.TurnStatus) {
	h.engine.Update(func() {
		switch status.State {
		case remote.TurnDone:
			if status.Summary != "" {
				h.addNotice(chat.NoticeSuccess, "Paired computer turn done: "+status.Summary)
			}
		case remote.TurnFailed:
			summary := status.Summary
			if summary == "" {
				summary = "turn failed"
			}
			h.addNotice(chat.NoticeWarning, "Paired computer turn failed: "+summary)
		}
		h.engine.RequestRender()
	})
}

// handleRemotePromptSubmit feeds a text prompt from a paired computer through
// the normal input path: it dispatches when idle and queues like a follow-up
// while streaming. It can never start a tool call directly.
func (h *Host) handleRemotePromptSubmit(text string) {
	h.engine.Update(func() {
		h.submitRemotePrompt(text)
	})
}

func (h *Host) submitRemotePrompt(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	log.Logger().Debug("remote prompt submitted", zap.Int("chars", len(text)))
	h.Submit(text)
}

// handleRemotePermissionRequest shows an approval from another computer's
// agent when this TUI is the paired computer.
func (h *Host) handleRemotePermissionRequest(req remote.PermissionRequest) {
	h.engine.Update(func() {
		h.presentRemotePermission(req)
	})
}

func (h *Host) presentRemotePermission(req remote.PermissionRequest) {
	if _, exists := h.remoteApprovalPrompts[req.ID]; exists {
		return
	}
	h.remoteApprovalPrompts[req.ID] = nil
	h.enqueueDockedPrompt(func() {
		if _, pending := h.remoteApprovalPrompts[req.ID]; !pending {
			return
		}
		if req.Expires > 0 && time.Now().UnixMilli() >= req.Expires {
			delete(h.remoteApprovalPrompts, req.ID)
			return
		}
		view := &perm.PermissionRequest{
			ToolName:    req.Tool,
			Description: strings.TrimSpace("Requested by a paired computer · " + req.Summary),
			Arguments:   req.Args,
		}
		var prompt *overlay.Approval
		prompt = overlay.NewApproval(view, func(choice overlay.ApprovalChoice) {
			h.dismissDockedPromptIf(prompt)
			if _, pending := h.remoteApprovalPrompts[req.ID]; !pending {
				return
			}
			delete(h.remoteApprovalPrompts, req.ID)
			resp := remote.PermissionResponse{ID: req.ID, Decision: remote.PermissionDeny}
			switch choice {
			case overlay.ApprovalAllowOnce:
				resp.Decision = remote.PermissionAllow
			case overlay.ApprovalAllowAlways, overlay.ApprovalAllowProject:
				resp.Decision = remote.PermissionAllow
				resp.Note = remote.PermissionNoteSession
			}
			h.broadcastRemoteControl(func(p remote.ControlPeer) int { return p.BroadcastPermissionResponse(resp) })
			h.engine.RequestRender()
		})
		h.remoteApprovalPrompts[req.ID] = prompt
		h.showDockedPrompt(prompt)
	})
}

// handleRemotePermissionResolved dismisses a remote approval that was answered
// or withdrawn elsewhere.
func (h *Host) handleRemotePermissionResolved(res remote.PermissionResolved) {
	h.engine.Update(func() {
		h.dismissRemotePermission(res)
	})
}

func (h *Host) dismissRemotePermission(res remote.PermissionResolved) {
	prompt, ok := h.remoteApprovalPrompts[res.ID]
	if !ok {
		return
	}
	delete(h.remoteApprovalPrompts, res.ID)
	if prompt != nil {
		h.dismissDockedPromptIf(prompt)
		h.engine.RequestRender()
	}
}

// remotePermissionSummary is the short, human-readable line sent with a
// permission request. It mirrors what the local approval preview emphasizes.
func remotePermissionSummary(view *perm.PermissionRequest) string {
	if view == nil {
		return ""
	}
	switch {
	case view.BashMeta != nil && strings.TrimSpace(view.BashMeta.Command) != "":
		return truncateRunes(firstLine(view.BashMeta.Command), 160)
	case strings.TrimSpace(view.FilePath) != "":
		return truncateRunes(view.FilePath, 160)
	case strings.TrimSpace(view.Description) != "":
		return truncateRunes(firstLine(view.Description), 160)
	case len(view.Arguments) > 0:
		raw, err := json.Marshal(view.Arguments)
		if err == nil {
			return truncateRunes(string(raw), 160)
		}
	}
	return ""
}

// remotePermissionArgs builds a bounded argument preview. Bulk edit payloads
// are replaced by their size so full file contents never travel over the RPC.
func remotePermissionArgs(view *perm.PermissionRequest) map[string]any {
	if view == nil || len(view.Arguments) == 0 {
		return nil
	}
	out := make(map[string]any, len(view.Arguments))
	for key, value := range view.Arguments {
		switch key {
		case "content", "old_string", "new_string", "patch", "diff", "image", "images":
			if text, ok := value.(string); ok {
				out[key] = fmt.Sprintf("(%d bytes)", len(text))
				continue
			}
		}
		out[key] = previewValue(value, 120)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func previewValue(value any, limit int) any {
	switch v := value.(type) {
	case string:
		return truncateRunes(v, limit)
	case nil, bool, float64, int, int64:
		return v
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("<%T>", v)
		}
		return truncateRunes(string(raw), limit)
	}
}

func firstLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		return text[:idx]
	}
	return text
}

// remoteApprovalChoice maps a paired computer's answer onto the same choice a
// local key press would produce. A session allow degrades to allow-once when
// the prompt is once-only.
func remoteApprovalChoice(view *perm.PermissionRequest, resp remote.PermissionResponse) overlay.ApprovalChoice {
	if resp.Decision != remote.PermissionAllow {
		return overlay.ApprovalReject
	}
	if resp.Note == remote.PermissionNoteSession && (view == nil || !view.OnceOnly) {
		return overlay.ApprovalAllowAlways
	}
	return overlay.ApprovalAllowOnce
}

func approvalResolvedDecision(choice overlay.ApprovalChoice) string {
	if choice == overlay.ApprovalReject {
		return remote.PermissionResolvedDenied
	}
	return remote.PermissionResolvedAllowed
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
