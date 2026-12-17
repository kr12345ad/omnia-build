package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	oldchat "github.com/genai-io/san/internal/app/tuilegacy/chat"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/task"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/sdk-go/pkg/ai"
)

// subagentFocusState holds the child-session view shown in the main
// transcript area while the composer is bound to a subagent. Opening a
// subagent mirrors OpenCode's child-session TUI: full transcript and tool
// cards, live status, a location bar above the prompt, direct prompting, and
// Esc back to the parent session.
type subagentFocusState struct {
	taskID        string
	sessionID     string
	parentTitle   string
	agentName     string
	title         string
	status        string
	optimistic    []string
	fingerprint   string
	lastRefresh   time.Time
	cachedInfo    task.TaskInfo
	hasCachedInfo bool
}

func (h *Host) sessionDisplayTitle() string {
	title := ""
	if h.session != nil {
		snap := h.session.Snapshot()
		if stateTitle := snap.State().Title; stateTitle != nil {
			title = strings.TrimSpace(*stateTitle)
		}
		if title == "" && h.sessions != nil {
			if attrs, err := h.sessions.Attrs(context.Background(), h.session.ID()); err == nil {
				title = strings.TrimSpace(attrs.Title)
			}
		}
		if title == "" {
			title = strings.TrimSpace(snap.LastUserPrompt())
		}
	}
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "main session"
	}
	runes := []rune(title)
	if len(runes) > 32 {
		title = string(runes[:31]) + "…"
	}
	return title
}

// resolveSubagentSessionID finds the native child session for a task. While a
// run is active TaskInfo.AgentSessionID is not updated yet, so we look up the
// child created with Parent=<current session> and AgentID=<task ID>.
func (h *Host) resolveSubagentSessionID(info task.TaskInfo) string {
	if info.AgentSessionID != "" {
		return info.AgentSessionID
	}
	if h.sessions == nil || h.session == nil || info.ID == "" {
		return ""
	}
	page, err := h.sessions.List(context.Background(), session.ListQuery{
		Parent: h.session.ID(),
		All:    true,
		Limit:  100,
	})
	if err != nil {
		return ""
	}
	found, newest := "", int64(-1)
	for _, item := range page.Items {
		if item.AgentID != info.ID {
			continue
		}
		if item.CreatedAt >= newest {
			found, newest = item.SessionID, item.CreatedAt
		}
	}
	return found
}

func subagentFocusStatus(info task.TaskInfo) string {
	if info.Status == "" {
		return ""
	}
	return string(info.Status)
}

func (h *Host) openSubagentSession(taskID string) {
	info, ok := h.subagentInfo(taskID)
	if !ok {
		h.addNotice(chat.NoticeError, fmt.Sprintf("Agent task not found: %s", taskID))
		return
	}
	if info.ParentSessionID != "" && h.session != nil && info.ParentSessionID != h.session.ID() {
		h.addNotice(chat.NoticeError, "Subagent belongs to a different session.")
		return
	}
	if h.streaming || h.compacting {
		h.addNotice(chat.NoticeWarning, "Wait for the current turn to finish before opening a subagent.")
		return
	}
	h.dismissOverlay()
	h.clearDockedPrompt()
	h.layout.Suggestions.Clear()
	h.layout.Composer.SetText("")

	focus := h.subagentFocus
	if focus == nil || focus.taskID != taskID {
		focus = &subagentFocusState{taskID: taskID}
		h.subagentFocus = focus
	}
	focus.cachedInfo = info
	focus.hasCachedInfo = true
	focus.parentTitle = h.sessionDisplayTitle()
	focus.agentName = strings.TrimSpace(info.AgentName)
	focus.title = strings.TrimSpace(info.Description)
	if focus.title == "" {
		focus.title = subagentLabel(info)
	}
	if sid := h.resolveSubagentSessionID(info); sid != "" {
		focus.sessionID = sid
	}
	h.layout.SubagentBar.Set(focus.parentTitle, focus.agentName, focus.title, subagentFocusStatus(info))
	h.refreshSubagentFocus(true)
	h.engine.SetFocus(h.layout.Composer)
	h.engine.RequestRender()
}

func (h *Host) clearSubagentFocusState() {
	h.subagentFocus = nil
	h.deferredMainMail = nil
	if h.layout != nil && h.layout.SubagentBar != nil {
		h.layout.SubagentBar.Clear()
	}
}

func (h *Host) exitSubagentFocus() {
	if h.subagentFocus == nil {
		return
	}
	h.clearSubagentFocusState()
	if h.layout != nil {
		h.layout.Composer.SetText("")
		h.layout.Suggestions.Clear()
	}
	h.rebuildTranscriptFromSession()
	if h.layout != nil && h.engine != nil {
		h.engine.SetFocus(h.layout.Composer)
		h.engine.RequestRender()
	}
	if len(h.deferredMainMail) > 0 && h.session != nil {
		pending := h.deferredMainMail
		h.deferredMainMail = nil
		owner := h.session
		for _, msg := range pending {
			h.deliverMainMail(owner, msg)
		}
	}
}

func (h *Host) submitSubagentPrompt(text string) {
	focus := h.subagentFocus
	if focus == nil {
		return
	}
	notice, err := h.promptSubagentTask(focus.taskID, text)
	if err != nil {
		h.addNotice(chat.NoticeError, "Subagent prompt failed: "+err.Error())
		return
	}
	focus.optimistic = append(focus.optimistic, text)
	if notice != "" {
		h.showToast(notice)
	}
	h.refreshSubagentFocus(true)
}

// refreshSubagentFocus re-reads the child session and task status and rebuilds
// the focused transcript when something changed. force skips the throttle and
// fingerprint early-return; it returns true when the view changed.
func (h *Host) refreshSubagentFocus(force bool) bool {
	focus := h.subagentFocus
	if focus == nil || h.layout == nil {
		return false
	}
	now := time.Now()
	if !force && now.Sub(focus.lastRefresh) < 300*time.Millisecond {
		return false
	}
	focus.lastRefresh = now

	var info task.TaskInfo
	hasInfo := false
	if h.tasks != nil {
		if bg, ok := h.tasks.Get(focus.taskID); ok && bg.GetType() == task.TaskTypeAgent {
			info = bg.GetStatus()
			hasInfo = true
		}
	}
	if !hasInfo && focus.hasCachedInfo {
		info = focus.cachedInfo
		hasInfo = true
	}
	if !hasInfo {
		if found, ok := h.subagentInfo(focus.taskID); ok {
			info = found
			hasInfo = true
		}
	}
	if hasInfo {
		focus.cachedInfo = info
		focus.hasCachedInfo = true
		if focus.agentName == "" {
			focus.agentName = strings.TrimSpace(info.AgentName)
		}
		if sid := h.resolveSubagentSessionID(info); sid != "" && sid != focus.sessionID {
			focus.sessionID = sid
		}
	}

	var rows []core.ChatMessage
	var proj session.Projection
	found := false
	if h.sessions != nil && focus.sessionID != "" {
		if snapshot, err := h.sessions.Read(context.Background(), focus.sessionID); err == nil {
			proj = snapshot
			rows = h.sessions.ChatRows(proj)
			found = true
		}
	}
	if found {
		// Drop optimistic prompts once their delivered user message appears.
		remaining := focus.optimistic[:0]
		for _, prompt := range focus.optimistic {
			seen := false
			for _, row := range rows {
				if row.Role != core.ChatUser || row.ToolResult != nil {
					continue
				}
				if strings.Contains(row.Content, prompt) || strings.Contains(row.DisplayContent, prompt) {
					seen = true
					break
				}
			}
			if !seen {
				remaining = append(remaining, prompt)
			}
		}
		focus.optimistic = remaining
	}

	fingerprint := h.subagentFocusFingerprint(focus, info, hasInfo, found, proj, rows)
	if !force && fingerprint == focus.fingerprint {
		return false
	}
	focus.fingerprint = fingerprint

	if hasInfo {
		status := subagentFocusStatus(info)
		title := strings.TrimSpace(info.Description)
		if title == "" {
			title = focus.title
		}
		if title == "" {
			title = subagentLabel(info)
		}
		if strings.TrimSpace(info.AgentName) != "" {
			focus.agentName = strings.TrimSpace(info.AgentName)
		}
		focus.status = status
		h.layout.SubagentBar.Set(focus.parentTitle, focus.agentName, title, status)
	} else {
		h.layout.SubagentBar.Set(focus.parentTitle, focus.agentName, focus.title, focus.status)
	}

	FollowEnd := h.layout.Transcript.FollowingEnd()
	h.layout.Document.Clear()
	h.allTools = nil
	h.allEnvelopes = nil
	h.allAssistants = nil
	h.activeSideNotes = nil
	clear(h.activeTools)
	clear(h.agentIdentities)
	h.nextAgentColor = 0

	if found && len(rows) > 0 {
		h.renderSubagentRows(rows)
	} else {
		h.renderSubagentFallback(info, hasInfo)
	}
	for _, prompt := range focus.optimistic {
		h.layout.Document.Add(chat.NewUserMessage(prompt))
	}
	if hasInfo {
		switch info.Status {
		case task.StatusRunning:
			status := "Running"
			if progress := strings.TrimSpace(info.Progress); progress != "" {
				status += " · " + progress
			} else if live := strings.TrimSpace(info.LiveView); live != "" {
				status += " · " + live
			}
			h.layout.Document.Add(chat.NewNotice(chat.NoticeInfo, status))
		case task.StatusFailed:
			if msg := strings.TrimSpace(info.Error); msg != "" {
				h.layout.Document.Add(chat.NewNotice(chat.NoticeError, msg))
			}
		case task.StatusStopped, task.StatusKilled:
			h.layout.Document.Add(chat.NewNotice(chat.NoticeWarning, "Subagent stopped."))
		}
	}
	if force || FollowEnd {
		h.layout.Transcript.ScrollToEnd()
	}
	return true
}

func (h *Host) subagentFocusFingerprint(focus *subagentFocusState, info task.TaskInfo, hasInfo, found bool, proj session.Projection, rows []core.ChatMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%t|%d|%d|", focus.taskID, focus.sessionID, found, len(rows), len(focus.optimistic))
	if found {
		fmt.Fprintf(&b, "%d|%d|", proj.Head(), len(proj.Messages()))
		if n := len(rows); n > 0 {
			last := rows[n-1]
			fmt.Fprintf(&b, "%s|%d|%d|", last.ID, len(last.Content), len(last.DisplayContent))
		}
	}
	if hasInfo {
		fmt.Fprintf(&b, "%d|%s|%s|%s|%s|%s|%d|%d|%d|%d", info.Attempt, info.Status, info.AgentName, info.Description, info.Progress, info.Error, len(info.Output), len(info.Result), info.StepCount, info.TokenUsage)
	}
	return b.String()
}

func (h *Host) renderSubagentFallback(info task.TaskInfo, hasInfo bool) {
	if hasInfo {
		if desc := strings.TrimSpace(info.Description); desc != "" {
			h.layout.Document.Add(chat.NewUserMessage(desc))
		}
		body := strings.TrimSpace(info.Output)
		if body == "" {
			body = strings.TrimSpace(info.Result)
		}
		if body != "" {
			am := chat.NewAssistantMessage(h.thinking)
			am.SetText(body)
			am.Finish(false)
			h.allAssistants = append(h.allAssistants, am)
			h.layout.Document.Add(am)
		}
		if len(info.Activity) > 0 && info.Status == task.StatusRunning {
			h.layout.Document.Add(chat.NewNotice(chat.NoticeInfo, strings.Join(info.Activity, "\n")))
		}
	}
}

func (h *Host) renderSubagentRows(rows []core.ChatMessage) {
	results := make(map[string]core.ToolResult)
	toolDetails := make(map[string]any)
	for _, msg := range rows {
		if msg.ToolResult != nil {
			results[msg.ToolResult.ToolCallID] = *msg.ToolResult
			if msg.ToolDetails != nil {
				toolDetails[msg.ToolResult.ToolCallID] = msg.ToolDetails
			}
		}
	}
	colors := h.agentColors()
	memStore := h.autoMemoryStore()
	for _, msg := range rows {
		switch msg.Role {
		case core.ChatUser:
			if msg.ToolResult != nil {
				continue
			}
			if oldchat.IsAgentEnvelope(msg.Content) {
				env := chat.NewAgentEnvelope(msg.Content, h.agentIdentities, colors)
				env.SetMemberColors(h.grp.colors)
				env.SetExpanded(h.expanded)
				h.allEnvelopes = append(h.allEnvelopes, env)
				h.layout.Document.Add(env)
				continue
			}
			if core.IsCompactSummary(msg.Content) {
				summaryLabel := strings.TrimSpace(msg.DisplayContent)
				if summaryLabel == "" {
					summaryLabel = "≡ Conversation compacted."
				}
				h.layout.Document.Add(chat.NewNotice(chat.NoticeInfo, summaryLabel))
				continue
			}
			display := msg.DisplayContent
			if display == "" {
				display = msg.Content
			}
			um := chat.NewUserMessage(display)
			if len(msg.Images) > 0 {
				imgs := make([]ai.Image, 0, len(msg.Images))
				for _, att := range msg.Images {
					im := att.Image
					if im.FileName == "" {
						im.FileName = att.Path
					}
					imgs = append(imgs, im)
				}
				um.SetImages(imgs)
			}
			h.layout.Document.Add(um)

		case core.ChatAssistant:
			am := chat.NewAssistantMessage(h.thinking)
			if msg.Thinking != "" {
				am.SetThinking(msg.Thinking, msg.ThinkingDuration)
			}
			if msg.Content != "" {
				am.SetText(msg.Content)
			}
			am.Finish(false)
			if !am.Empty() {
				h.allAssistants = append(h.allAssistants, am)
				h.layout.Document.Add(am)
			}
			for _, call := range msg.ToolCalls {
				h.reserveAgentCallIdentity(call.ID, call.Name, call.Input)
				if det, ok := toolDetails[call.ID]; ok {
					h.bindAgentResultIdentity(call.ID, det)
				}
				tc := chat.NewToolCall(call.ID, call.Name, call.Input, h.bashPreviewLines, h.agentPreviewLines)
				tc.SetExpanded(h.expanded)
				tc.SetAutoMemoryStore(memStore)
				tc.SetMemberColors(h.grp.colors)
				if tool.IsAgentToolName(call.Name) {
					tc.SetAgentContext(h.agentIdentities, colors)
				}
				if res, ok := results[call.ID]; ok {
					tc.SetResult(res.Content.Text(), res.IsError, toolDetails[call.ID])
					if imgs := chat.ExtractContentImages(res.Content); len(imgs) > 0 {
						tc.SetImages(imgs)
					}
				} else {
					// The call is committed but its result has not been
					// admitted yet: keep it live/spinning like the main turn.
					h.activeTools[call.ID] = tc
				}
				h.allTools = append(h.allTools, tc)
				h.layout.Document.Add(tc)
			}

		case core.ChatNotice:
			h.layout.Document.Add(chat.NewNotice(chat.NoticeInfo, msg.Content))
		}
	}
}
