package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/genai-io/san/internal/app/tui/chat"
	oldchat "github.com/genai-io/san/internal/app/tui/render"
	"github.com/genai-io/san/internal/contextpack"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/llm"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/snapshot"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func parseResumeTarget(raw string) (string, uint64, error) {
	id, seqText, hasAt := strings.Cut(strings.TrimSpace(raw), "@")
	if !hasAt {
		return id, 0, nil
	}
	seq, err := strconv.ParseUint(seqText, 10, 64)
	if err != nil || seq == 0 {
		return "", 0, fmt.Errorf("invalid branch seq %q in %q", seqText, raw)
	}
	return id, seq, nil
}

func validateResumeDirectory(history session.Projection, requested string) (bool, error) {
	initial := history.Identity().InitialCWD
	if saved := history.State().ExecutionCWD; saved != nil {
		err := session.ValidateResumeDirectory(*saved, requested)
		if err != nil && initial != "" && session.ValidateResumeDirectory(initial, requested) == nil {
			return true, nil
		}
		return false, err
	}
	return false, session.ValidateResumeDirectory(initial, requested)
}

func (h *Host) openOrResumeSession(ctx context.Context) error {
	if h.sessions == nil {
		return nil
	}
	if h.runOpts.ResumeID != "" {
		return h.resumeSessionByID(ctx, h.runOpts.ResumeID)
	}
	if h.runOpts.Continue {
		page, err := h.sessions.List(ctx, session.ListQuery{Limit: 20, WithMessages: true})
		if err == nil {
			for _, item := range page.Items {
				if item.Overview.Parent == "" {
					return h.resumeSessionByID(ctx, item.SessionID)
				}
			}
		}
	}
	sess, err := h.sessions.NewDraft(ctx, session.CreateOptions{
		ID:         session.NewSessionID(),
		InitialCWD: h.cwd,
	})
	if err != nil {
		return err
	}
	h.session = sess
	return nil
}

func (h *Host) resumeSessionByID(ctx context.Context, rawID string) error {
	h.clearSubagentFocusState()
	h.clearRedoStack()
	id, targetHead, err := parseResumeTarget(rawID)
	if err != nil {
		return err
	}
	if h.sessions == nil {
		return fmt.Errorf("session store unavailable")
	}
	history, err := h.sessions.Read(ctx, id)
	if err != nil {
		return err
	}
	if targetHead != 0 {
		history, err = history.SnapshotAt(targetHead)
		if err != nil {
			return err
		}
	}
	resetCWD, err := validateResumeDirectory(history, h.cwd)
	if err != nil {
		return err
	}
	if h.runtime != nil && h.runtime.Active() {
		h.stopPumps()
		_ = h.runtime.Stop(ctx)
	}
	if h.session != nil {
		_ = h.session.Close()
		h.session = nil
	}
	sess, err := h.sessions.Open(ctx, id)
	if err != nil {
		return err
	}
	if targetHead != 0 {
		if err := sess.SwitchBranch(ctx, targetHead); err != nil {
			_ = sess.Close()
			return err
		}
	}
	if resetCWD {
		_ = sess.Append(ctx, session.Event{
			Payload: session.SessionUpdatePayload{
				State: &session.StatePatch{ExecutionCWD: session.SetField(h.cwd)},
			},
		})
	}
	h.cancelAutopilot()
	h.cancelMemoryUpdate()
	h.teardownAutoSkill()
	h.retireFlowMain()
	h.clearPromptSuggestion()
	h.compressions = 0
	h.session = sess
	if h.tracker != nil {
		_ = h.tracker.SetStorageDir("")
	}
	h.initTaskStorage(sess.ID())
	if h.reminders != nil {
		h.reminders.ResetConversation()
	}
	h.clearDockedPrompt()
	if h.engine != nil {
		h.engine.ClearImages()
	}
	h.rebuildTranscriptFromSession()
	h.restoreSessionMetadata()
	h.bindSessionLifecycle()
	h.syncActiveRecipe()
	// Backfill state omitted by older/cancelled runs once the session is live.
	h.persistSessionState()
	return nil
}

func (h *Host) resetConversation() {
	h.clearSubagentFocusState()
	h.clearRedoStack()
	if h.runtime != nil && h.runtime.Active() {
		h.stopPumps()
		_ = h.runtime.Stop(context.Background())
	}
	if h.session != nil {
		_ = h.session.Close()
		h.session = nil
	}
	if h.sessions != nil {
		if sess, err := h.sessions.NewDraft(context.Background(), session.CreateOptions{
			ID:         session.NewSessionID(),
			InitialCWD: h.cwd,
		}); err == nil {
			h.session = sess
		}
	}
	h.cancelAutopilot()
	h.cancelMemoryUpdate()
	h.teardownAutoSkill()
	h.retireFlowMain()
	h.clearPromptSuggestion()
	h.compressions = 0
	h.releaseGroupOnSwitch()
	h.pendingQueue = nil
	h.queuedImages = nil
	if h.layout != nil && h.layout.Queue != nil {
		h.layout.Queue.SetItems(nil)
	}
	h.clearPendingImages()
	h.beforeGoal = nil
	h.autopilotContinuations = 0
	h.autopilotRecoveries = 0
	h.autopilotOfferDismissed = false
	h.autoPilot.Mission = ""
	h.autoPilot.MissionState = ""
	h.rebuildAutopilotJudge()
	h.refreshMissionOffer()
	if h.reminders != nil {
		h.reminders.ResetConversation()
	}
	if h.fileCache != nil {
		h.fileCache.Clear()
	}
	h.contextTokens = 0
	h.cacheUsage = contextpack.Usage{}
	h.cost = llm.CostTotal{}
	h.compressions = 0
	h.activeAssistant = nil
	h.lastFailedAssistant = nil
	clear(h.activeTools)
	h.activeSideNotes = nil
	h.allTools = nil
	h.allEnvelopes = nil
	h.allAssistants = nil
	clear(h.agentIdentities)
	h.nextAgentColor = 0
	clear(h.taskCompletionsShown)
	clear(h.awaitingTaskApprovals)
	clear(h.subagentNotices)
	if h.tracker != nil {
		_ = h.tracker.SetStorageDir("")
		h.tracker.Reset()
	}
	h.refreshTracker()
	h.layout.Document.Clear()
	h.clearDockedPrompt()
	if h.engine != nil {
		h.engine.ClearImages()
	}
	if h.layout.Welcome != nil {
		h.layout.Document.Add(h.layout.Welcome)
	}
	h.bindSessionLifecycle()
	h.syncActiveRecipe()
	h.layout.Transcript.ScrollToEnd()
	h.refreshStatus()
	h.engine.RequestRender()
}

// handleUndoCommand reverts the most recent user turn on the active branch and
// reports how many messages were removed above the composer bar.
func (h *Host) handleUndoCommand() {
	if h.subagentFocus != nil {
		h.addNotice(chat.NoticeInfo, "Exit the subagent view with Esc before using /undo.")
		return
	}
	if h.streaming || h.compacting {
		h.addNotice(chat.NoticeWarning, "Wait for the current turn to finish before using /undo.")
		return
	}
	if h.session == nil {
		h.showWaitFlash("No messages to revert")
		return
	}
	from := h.session.Head()
	tree := h.session.Tree()
	target, reverted, ok := tree.UndoTarget()
	if !ok {
		h.showWaitFlash("No messages to revert")
		return
	}
	rollback := h.restoreFilesForBranchChange(tree, from, target, false)
	ctx := context.Background()
	var proj session.Projection
	var err error
	if h.runtime != nil && h.runtime.Active() {
		proj, err = h.runtime.SwitchBranch(ctx, h.session, target)
	} else {
		if err = h.session.SwitchBranch(ctx, target); err == nil {
			proj = h.session.Snapshot()
		}
	}
	if err != nil {
		h.addNotice(chat.NoticeError, fmt.Sprintf("Undo failed: %v", err))
		return
	}
	if from != target {
		if h.redoSessionID != h.session.ID() {
			h.redoHeads = nil
			h.redoSessionID = h.session.ID()
		}
		h.redoHeads = append(h.redoHeads, from)
	}
	h.clearDockedPrompt()
	if h.reminders != nil {
		h.reminders.RestoreHistory(proj.Messages())
	}
	h.rebuildTranscriptFromSession()
	if len(rollback.Restored) > 0 {
		h.addNotice(chat.NoticeSuccess, formatUndoRestoredNotice(rollback))
	}
	if rollback.Err != nil {
		h.addNotice(chat.NoticeWarning, fmt.Sprintf("Some files could not be rolled back: %v", rollback.Err))
	}
	if reverted == 1 {
		h.showWaitFlash("1 message reverted")
	} else {
		h.showWaitFlash(fmt.Sprintf("%d messages reverted", reverted))
	}
}

// handleRedoCommand returns to the branch head left by the most recent /undo,
// restoring its messages and the file changes reverted with it.
func (h *Host) handleRedoCommand() {
	if h.subagentFocus != nil {
		h.addNotice(chat.NoticeInfo, "Exit the subagent view with Esc before using /redo.")
		return
	}
	if h.streaming || h.compacting {
		h.addNotice(chat.NoticeWarning, "Wait for the current turn to finish before using /redo.")
		return
	}
	if h.session == nil {
		h.showWaitFlash("Nothing to redo")
		return
	}
	if len(h.redoHeads) == 0 || (h.redoSessionID != "" && h.redoSessionID != h.session.ID()) {
		snap := h.session.Snapshot()
		if derived := session.RedoHeadsFromHistory(snap.Events(), h.session.Tree()); len(derived) > 0 {
			h.redoHeads = derived
			h.redoSessionID = h.session.ID()
		} else {
			h.clearRedoStack()
			h.showWaitFlash("Nothing to redo")
			return
		}
	}
	redoHead := h.redoHeads[len(h.redoHeads)-1]
	current := h.session.Head()
	tree := h.session.Tree()
	if redoHead == 0 || redoHead == current {
		h.showWaitFlash("Nothing to redo")
		return
	}
	if _, ok := tree.Node(redoHead); !ok || tree.CommonAncestor(redoHead, current) != current {
		h.redoHeads = h.redoHeads[:len(h.redoHeads)-1]
		h.showWaitFlash("Nothing to redo")
		return
	}
	oldSnap := h.session.Snapshot()
	oldCount := len(oldSnap.Messages())
	restored := h.restoreFilesForBranchChange(tree, redoHead, current, true)
	ctx := context.Background()
	var proj session.Projection
	var err error
	if h.runtime != nil && h.runtime.Active() {
		proj, err = h.runtime.SwitchBranch(ctx, h.session, redoHead)
	} else {
		if err = h.session.SwitchBranch(ctx, redoHead); err == nil {
			proj = h.session.Snapshot()
		}
	}
	if err != nil {
		h.addNotice(chat.NoticeError, fmt.Sprintf("Redo failed: %v", err))
		return
	}
	h.redoHeads = h.redoHeads[:len(h.redoHeads)-1]
	h.clearDockedPrompt()
	if h.reminders != nil {
		h.reminders.RestoreHistory(proj.Messages())
	}
	h.rebuildTranscriptFromSession()
	if len(restored.Restored) > 0 {
		h.addNotice(chat.NoticeSuccess, formatUndoRestoredNotice(restored))
	}
	if restored.Err != nil {
		h.addNotice(chat.NoticeWarning, fmt.Sprintf("Some files could not be restored: %v", restored.Err))
	}
	restoredCount := len(proj.Messages()) - oldCount
	if restoredCount < 0 {
		restoredCount = 0
	}
	if restoredCount == 1 {
		h.showWaitFlash("1 message restored")
	} else {
		h.showWaitFlash(fmt.Sprintf("%d messages restored", restoredCount))
	}
}

// restoreFilesForBranchChange restores files touched by tool calls on the
// abandoned path between from (the branch tip being left) and target (the
// common ancestor), including calls made by subagent sessions spawned in the
// reverted turn. Undo (toAfter=false) restores newest first to before-state
// trees; redo (toAfter=true) restores oldest first to after-state trees.
// Missing entries (old sessions or no file changes) are skipped silently;
// failures leave message reversion intact and are reported.
func (h *Host) restoreFilesForBranchChange(tree session.Tree, from, target uint64, toAfter bool) snapshot.RollbackResult {
	if h.session == nil {
		return snapshot.RollbackResult{}
	}
	snap := h.session.Snapshot()
	workspace := snap.Identity().InitialCWD
	if workspace == "" {
		workspace = h.cwd
	}
	var result snapshot.RollbackResult
	merge := func(r snapshot.RollbackResult, err error) {
		if err != nil && r.Err == nil {
			r.Err = err
		}
		result.Calls += r.Calls
		seen := make(map[string]bool, len(result.Restored))
		for _, p := range result.Restored {
			seen[p] = true
		}
		for _, p := range r.Restored {
			if !seen[p] {
				seen[p] = true
				result.Restored = append(result.Restored, p)
			}
		}
		if r.Err != nil {
			if result.Err == nil {
				result.Err = r.Err
			} else {
				result.Err = fmt.Errorf("%v; %w", result.Err, r.Err)
			}
		}
	}
	restoreCalls := func(tracker *snapshot.Tracker, callIDs []string) {
		if tracker == nil || len(callIDs) == 0 {
			return
		}
		if toAfter {
			r, err := tracker.Redo(callIDs)
			merge(r, err)
			return
		}
		reversed := make([]string, len(callIDs))
		for i := range callIDs {
			reversed[len(callIDs)-1-i] = callIDs[i]
		}
		r, err := tracker.Rollback(reversed)
		merge(r, err)
	}

	abandoned := tree.Abandoned(from, target)
	callIDs := session.ToolCallIDs(abandoned)
	restoreCalls(snapshot.TrackerForSession(h.session.Path(), workspace), callIDs)

	if h.sessions == nil {
		return result
	}
	childIDs, taskIDs := session.ChildSessionReferences(abandoned)
	if len(taskIDs) > 0 {
		childIDs = append(childIDs, h.resolveSubagentSessionsForTaskIDs(taskIDs)...)
	}
	visited := map[string]bool{}
	var walk func(ids []string, depth int)
	walk = func(ids []string, depth int) {
		if depth > 4 || len(ids) == 0 {
			return
		}
		for _, id := range ids {
			if visited[id] || session.ValidateStorageID(id) != nil {
				continue
			}
			visited[id] = true
			proj, err := h.sessions.Read(context.Background(), id)
			if err != nil {
				continue
			}
			events := proj.Events()
			tracker := snapshot.NewTracker(snapshot.DirForSessionID(h.sessions.ProjectDir(), id), workspace)
			restoreCalls(tracker, session.ToolCallIDs(events))
			nestedIDs, nestedTasks := session.ChildSessionReferences(events)
			if len(nestedTasks) > 0 {
				nestedIDs = append(nestedIDs, h.resolveSubagentSessionsForTaskIDs(nestedTasks)...)
			}
			walk(nestedIDs, depth+1)
		}
	}
	walk(childIDs, 0)
	return result
}

// resolveSubagentSessionsForTaskIDs maps background task IDs recorded in
// abandoned Agent tool results to their child sessions.
func (h *Host) resolveSubagentSessionsForTaskIDs(taskIDs []string) []string {
	if h.sessions == nil || len(taskIDs) == 0 {
		return nil
	}
	wanted := make(map[string]bool, len(taskIDs))
	for _, id := range taskIDs {
		if id != "" {
			wanted[id] = true
		}
	}
	page, err := h.sessions.List(context.Background(), session.ListQuery{All: true, Limit: 200})
	if err != nil {
		return nil
	}
	var out []string
	for _, item := range page.Items {
		if wanted[item.AgentID] {
			out = append(out, item.SessionID)
		}
	}
	return out
}

func (h *Host) clearRedoStack() {
	h.redoHeads = nil
	h.redoSessionID = ""
}

func formatUndoRestoredNotice(result snapshot.RollbackResult) string {
	paths := result.Restored
	if len(paths) == 0 {
		return ""
	}
	const maxShown = 4
	shown := paths
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}
	suffix := ""
	if len(paths) > maxShown {
		suffix = fmt.Sprintf(" (+%d more)", len(paths)-maxShown)
	}
	noun := "files"
	if len(paths) == 1 {
		noun = "file"
	}
	return fmt.Sprintf("Restored %d %s: %s%s", len(paths), noun, strings.Join(shown, ", "), suffix)
}

// syncActiveRecipe reflects the most recently bound recipe into the status
// snapshot. The binding store is the source of truth; a new session simply has
// no bindings.
func (h *Host) syncActiveRecipe() {
	h.activeRecipe = ""
	if h.recipeBindings == nil || h.session == nil {
		return
	}
	bindings := h.recipeBindings.ForSession(h.session.ID())
	if len(bindings) > 0 {
		h.activeRecipe = bindings[len(bindings)-1].Name
	}
}

func (h *Host) rebuildTranscriptFromSession() {
	h.layout.Document.Clear()
	h.allTools = nil
	h.allEnvelopes = nil
	h.allAssistants = nil
	h.activeSideNotes = nil
	clear(h.activeTools)
	clear(h.agentIdentities)
	h.nextAgentColor = 0
	clear(h.taskCompletionsShown)
	clear(h.subagentNotices)
	if h.session == nil || h.sessions == nil {
		return
	}
	snap := h.session.Snapshot()
	rows := h.sessions.ChatRows(snap)
	h.contextTokens = lastBranchContextTokens(&snap)
	usage := snap.TotalUsage()
	h.cacheUsage = contextpack.Usage{
		InputTokens:      usage.Input,
		CacheReadTokens:  usage.CacheRead,
		CacheWriteTokens: usage.CacheWrite,
	}
	if len(rows) == 0 && h.layout.Welcome != nil {
		h.layout.Document.Add(h.layout.Welcome)
	}

	// Index tool results and typed ToolDetails by ToolCallID so settled ToolCalls
	// replay with the exact same shell/agent layout as live turns.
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
			if msg.AutopilotNote != "" {
				um.SetAutopilotNote(msg.AutopilotNote)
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
				}
				h.allTools = append(h.allTools, tc)
				h.layout.Document.Add(tc)
			}

		case core.ChatNotice:
			switch {
			case msg.AgentNotice:
				if oldchat.IsAgentEnvelope(msg.Content) {
					env := chat.NewAgentEnvelope(msg.Content, h.agentIdentities, colors)
					env.SetMemberColors(h.grp.colors)
					env.SetExpanded(h.expanded)
					h.allEnvelopes = append(h.allEnvelopes, env)
					h.layout.Document.Add(env)
				} else {
					h.layout.Document.Add(chat.NewAgentNotice(msg.Content, h.grp.colors))
				}
			case msg.AutoMemoryRecallNotice != nil:
				h.layout.Document.Add(chat.NewMemoryRecallNotice(msg.AutoMemoryRecallNotice.Titles, msg.AutoMemoryRecallNotice.Compact))
			case strings.HasPrefix(msg.Content, "/memory-recalled "):
				raw := strings.TrimPrefix(msg.Content, "/memory-recalled ")
				if data, ok := chat.ParseMemoryRecallNotice(raw); ok {
					h.layout.Document.Add(chat.NewMemoryRecallNotice(data.Titles, data.Compact))
				}
			case msg.AutoMemoryUpdated:
				h.layout.Document.Add(chat.NewMemoryUpdateNotice(msg.Content))
			case strings.HasPrefix(msg.Content, "/recap "):
				rest := strings.TrimPrefix(msg.Content, "/recap ")
				facts, body, _ := strings.Cut(rest, "\n\n")
				h.layout.Document.Add(chat.NewRecapNotice(facts, body))
			case strings.HasPrefix(msg.Content, "/btw "):
				rest := strings.TrimPrefix(msg.Content, "/btw ")
				q, a, _ := strings.Cut(rest, "\n\n")
				h.layout.Document.Add(chat.NewSideNoteSettled(q, a))
			default:
				h.layout.Document.Add(chat.NewNotice(chat.NoticeInfo, msg.Content))
			}
		}
	}
	h.layout.Transcript.ScrollToEnd()
	h.refreshStatus()
	h.engine.RequestRender()
}

func lastBranchContextTokens(proj *session.Projection) int {
	if proj == nil {
		return 0
	}
	events := proj.BranchEvents()
	turnStarts := make(map[uint64]bool)
	for _, ev := range events {
		if st, ok := ev.Payload.(*session.InferenceStartPayload); ok && st != nil && st.Purpose == session.PurposeTurn {
			turnStarts[ev.Seq] = true
		}
	}
	for i := len(events) - 1; i >= 0; i-- {
		fin, ok := events[i].Payload.(*session.InferenceFinishPayload)
		if !ok || fin == nil || fin.Usage == nil {
			continue
		}
		if events[i].Source != nil && len(turnStarts) > 0 && !turnStarts[events[i].Source.Seq] {
			continue
		}
		if total := fin.Usage.Total(); total > 0 {
			return total
		}
	}
	return 0
}
