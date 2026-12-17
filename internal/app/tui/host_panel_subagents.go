package tui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/runtime/mail"
	"github.com/genai-io/san/internal/task"
	"github.com/genai-io/san/internal/tool"
	agenttool "github.com/genai-io/san/internal/tool/agent"
)

func (h *Host) handleSubagentsCommand(args string) {
	args = strings.TrimSpace(args)
	if args == "" {
		h.openSubagentsPanel()
		return
	}
	sub, rest, _ := strings.Cut(args, " ")
	rest = strings.TrimSpace(rest)
	switch sub {
	case "prompt", "send":
		taskID, message, ok := strings.Cut(rest, " ")
		if !ok || strings.TrimSpace(taskID) == "" || strings.TrimSpace(message) == "" {
			h.addNotice(chat.NoticeInfo, "Usage: /subagents prompt <task-id> <message>")
			return
		}
		notice, err := h.promptSubagentTask(strings.TrimSpace(taskID), strings.TrimSpace(message))
		if err != nil {
			h.addNotice(chat.NoticeError, "Subagent prompt failed: "+err.Error())
			return
		}
		h.addNotice(chat.NoticeSuccess, notice)
	case "stop":
		if rest == "" {
			h.addNotice(chat.NoticeInfo, "Usage: /subagents stop <task-id>")
			return
		}
		if err := h.stopSubagentTask(rest); err != nil {
			h.addNotice(chat.NoticeError, "Stop failed: "+err.Error())
			return
		}
		h.addNotice(chat.NoticeSuccess, "Stopped subagent "+rest+".")
	default:
		h.addNotice(chat.NoticeInfo, "Usage: /subagents [prompt <task-id> <message> | stop <task-id>]")
	}
}

type subagentTreeNode struct {
	info     task.TaskInfo
	children []*subagentTreeNode
}

func (h *Host) subagentTasks() []task.TaskInfo {
	sessionID := ""
	if h.session != nil {
		sessionID = h.session.ID()
	}
	var out []task.TaskInfo
	seen := map[string]bool{}
	if h.tasks != nil {
		for _, bg := range h.tasks.List() {
			info := bg.GetStatus()
			if info.Type != task.TaskTypeAgent {
				continue
			}
			if sessionID != "" && info.ParentSessionID != "" && info.ParentSessionID != sessionID {
				continue
			}
			if info.ID != "" {
				seen[info.ID] = true
			}
			out = append(out, info)
		}
	}
	out = append(out, h.historicalSubagentTasks(seen)...)
	return out
}

func buildSubagentTree(tasks []task.TaskInfo) []*subagentTreeNode {
	byID := make(map[string]*subagentTreeNode, len(tasks))
	for _, info := range tasks {
		byID[info.ID] = &subagentTreeNode{info: info}
	}
	var roots []*subagentTreeNode
	for _, info := range tasks {
		node := byID[info.ID]
		parentID := info.ParentAgentTaskID
		if parentID == "" {
			parentID = info.ParentTaskID
		}
		parent := byID[parentID]
		if parent != nil && parentID != info.ID {
			parent.children = append(parent.children, node)
			continue
		}
		roots = append(roots, node)
	}
	var sortNodes func([]*subagentTreeNode)
	sortNodes = func(nodes []*subagentTreeNode) {
		sort.SliceStable(nodes, func(i, j int) bool {
			a, b := nodes[i].info, nodes[j].info
			if !a.StartTime.Equal(b.StartTime) {
				return a.StartTime.Before(b.StartTime)
			}
			return a.ID < b.ID
		})
		for _, node := range nodes {
			sortNodes(node.children)
		}
	}
	sortNodes(roots)
	return roots
}

func subagentDuration(info task.TaskInfo) time.Duration {
	if info.StartTime.IsZero() {
		return 0
	}
	if !info.EndTime.IsZero() {
		return info.EndTime.Sub(info.StartTime)
	}
	return time.Since(info.StartTime)
}

func subagentLabel(info task.TaskInfo) string {
	label := strings.TrimSpace(info.Description)
	if label == "" {
		label = strings.TrimSpace(info.AgentName)
	}
	if label == "" {
		label = "Agent"
	}
	return label
}

func (h *Host) buildSubagentRows() []overlay.ListRow {
	tasks := h.subagentTasks()
	roots := buildSubagentTree(tasks)
	var rows []overlay.ListRow
	var visit func(nodes []*subagentTreeNode, ancestor string, depth int)
	visit = func(nodes []*subagentTreeNode, ancestor string, depth int) {
		for i, node := range nodes {
			last := i == len(nodes)-1
			branch := ""
			childAncestor := ancestor
			if depth > 0 {
				if last {
					branch = "└─ "
					childAncestor += "   "
				} else {
					branch = "├─ "
					childAncestor += "│  "
				}
			}
			info := node.info
			label := subagentLabel(info)
			row := overlay.ListRow{
				ID:         info.ID,
				Name:       ancestor + branch + label,
				StateLabel: string(info.Status),
				Enabled:    info.Status == task.StatusCompleted,
				Warning:    info.Status == task.StatusRunning || info.Status == task.StatusStopped || info.Status == task.StatusKilled,
				Error:      info.Status == task.StatusFailed,
			}
			var descParts []string
			if info.AgentName != "" {
				descParts = append(descParts, info.AgentName)
			}
			if d := subagentDuration(info); d > 0 {
				descParts = append(descParts, d.Round(100*time.Millisecond).String())
			}
			if kids := len(node.children); kids > 0 {
				childWord := "children"
				if kids == 1 {
					childWord = "child"
				}
				descParts = append(descParts, fmt.Sprintf("%d %s", kids, childWord))
			}
			row.Description = strings.Join(descParts, " · ")
			rows = append(rows, row)
			visit(node.children, childAncestor, depth+1)
		}
	}
	visit(roots, "", 0)
	return rows
}

// subagentDetail retains the legacy text description helper used by tests and
// callers that request a compact summary outside the interactive child view.
func (h *Host) subagentDetail(info task.TaskInfo, depth int, children []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Subagent %s\n", info.ID)
	fmt.Fprintf(&b, "Description: %s\n", subagentLabel(info))
	if info.AgentName != "" {
		fmt.Fprintf(&b, "Agent: %s\n", info.AgentName)
	}
	fmt.Fprintf(&b, "Status: %s", info.Status)
	if info.Status == task.StatusRunning {
		fmt.Fprintf(&b, " (%s)", subagentDuration(info).Round(100*time.Millisecond))
	}
	b.WriteByte('\n')
	if depth > 0 {
		fmt.Fprintf(&b, "Tree depth: %d\n", depth)
	}
	if info.ParentAgentTaskID != "" {
		fmt.Fprintf(&b, "Parent agent: %s\n", info.ParentAgentTaskID)
	} else if info.ParentTaskID != "" {
		fmt.Fprintf(&b, "Parent task: %s\n", info.ParentTaskID)
	}
	if len(children) > 0 {
		fmt.Fprintf(&b, "Children: %s\n", strings.Join(children, ", "))
	}
	if !info.StartTime.IsZero() {
		fmt.Fprintf(&b, "Started: %s\n", info.StartTime.Format("2006-01-02 15:04:05"))
	}
	if info.StepCount > 0 || info.TokenUsage > 0 {
		fmt.Fprintf(&b, "Steps: %d · Tokens: %d\n", info.StepCount, info.TokenUsage)
	}
	if info.PermissionMode != "" {
		fmt.Fprintf(&b, "Permission mode: %s\n", info.PermissionMode)
	}
	if info.Error != "" {
		fmt.Fprintf(&b, "\nError:\n%s\n", info.Error)
	}
	body := strings.TrimSpace(info.Output)
	if body == "" && info.Result != "" {
		body = strings.TrimSpace(info.Result)
	}
	if body != "" {
		fmt.Fprintf(&b, "\nOutput:\n%s\n", body)
	}
	if info.OutputFile != "" {
		fmt.Fprintf(&b, "\nTranscript: %s\n", info.OutputFile)
	}
	fmt.Fprintf(&b, "\nPrompt: /subagents prompt %s <message>", info.ID)
	return b.String()
}

func (h *Host) openSubagentsPanel() {
	if h.tasks == nil {
		h.addNotice(chat.NoticeInfo, "No subagents yet.")
		return
	}
	build := func() []overlay.ListRow { return h.buildSubagentRows() }
	rows := build()
	if len(rows) == 0 {
		h.addNotice(chat.NoticeInfo, "No subagents yet. Use the Agent tool to delegate work; nested subagents appear as a tree here.")
		return
	}
	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(rows, overlay.ListPanelOptions{
		Glyph:          "⑂",
		Title:          "Subagents",
		Tagline:        fmt.Sprintf("%d agent(s) · tree view · live", len(rows)),
		Searchable:     true,
		ShowStatusDot:  true,
		ShowInlineDesc: true,
		SearchHint:     "Filter subagents...",
		EmptyMessage:   "No subagents match",
		Hints:          "↑/↓ navigate · Enter open · Ctrl+P prompt · Ctrl+X stop · Esc close",
		Shortcuts:      map[rune]string{'p': "prompt", 'x': "stop"},
		ConfirmActions: map[string]string{"stop": "stop"},
		OnAction: func(row overlay.ListRow, key string) {
			switch key {
			case "enter", "prompt":
				h.openSubagentSession(row.ID)
			case "stop":
				if err := h.stopSubagentTask(row.ID); err != nil {
					panel.SetStatus(err.Error(), true)
					return
				}
				panel.Reload(build())
				panel.SetStatus("Stopped subagent "+row.ID, false)
				h.engine.RequestRender()
			}
		},
		OnCancel: h.dismissOverlay,
	})
	h.showWideCard(panel)
	h.activeTaskViewer = panel
	h.activeTaskViewerBuild = build
}

func (h *Host) openSubagentPrompt(taskID string) {
	label := taskID
	if info, ok := h.subagentInfo(taskID); ok {
		label = subagentLabel(info)
	}
	h.dismissOverlay()
	var prompt *overlay.TextPrompt
	prompt = overlay.NewTextPrompt(
		fmt.Sprintf("Prompt %s (%s)", label, taskID),
		"Enter send · Esc cancel",
		func(value string, ok bool) {
			h.dismissDockedPromptIf(prompt)
			if ok && strings.TrimSpace(value) != "" {
				notice, err := h.promptSubagentTask(taskID, strings.TrimSpace(value))
				if err != nil {
					h.addNotice(chat.NoticeError, "Subagent prompt failed: "+err.Error())
				} else {
					h.addNotice(chat.NoticeSuccess, notice)
				}
			}
			h.openSubagentsPanel()
		},
	)
	h.showDockedPrompt(prompt)
}

func (h *Host) stopSubagentTask(taskID string) error {
	if h.tasks == nil {
		return errors.New("tasks unavailable")
	}
	bg, ok := h.tasks.Get(taskID)
	if !ok {
		if _, hist := h.subagentInfo(taskID); hist {
			return fmt.Errorf("subagent %s is not running", taskID)
		}
		return fmt.Errorf("agent task not found: %s", taskID)
	}
	if bg.GetType() != task.TaskTypeAgent {
		return fmt.Errorf("task %s is not a subagent", taskID)
	}
	if h.session != nil {
		info := bg.GetStatus()
		if info.ParentSessionID != "" && info.ParentSessionID != h.session.ID() {
			return errors.New("agent task belongs to a different session")
		}
	}
	info := bg.GetStatus()
	if err := h.tasks.KillAttempt(taskID, info.Attempt); err != nil {
		return err
	}
	if h.activeTaskViewer != nil && h.activeTaskViewerBuild != nil {
		h.activeTaskViewer.Reload(h.activeTaskViewerBuild())
	}
	if h.engine != nil {
		h.engine.RequestRender()
	}
	return nil
}

func (h *Host) promptSubagentTask(taskID, message string) (string, error) {
	if h.tasks == nil {
		return "", errors.New("tasks unavailable")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return "", errors.New("message is required")
	}
	bg, ok := h.tasks.Get(taskID)
	if !ok {
		if _, hist := h.subagentInfo(taskID); hist {
			return "", fmt.Errorf("subagent %s is from an earlier run and cannot be prompted; start a new agent instead", taskID)
		}
		return "", fmt.Errorf("agent task not found: %s", taskID)
	}
	if bg.GetType() != task.TaskTypeAgent {
		return "", fmt.Errorf("task %s is not a subagent", taskID)
	}
	info := bg.GetStatus()
	if h.session != nil && info.ParentSessionID != "" && info.ParentSessionID != h.session.ID() {
		return "", errors.New("agent task belongs to a different session")
	}
	label := subagentLabel(info)
	wrapped := agenttool.WrapAgentMessage(mail.Main, "Prompt from the user", message)
	if info.Status == task.StatusRunning {
		err := mail.SendErr(mail.Message{
			SessionID: info.ParentSessionID,
			From:      mail.Main,
			To:        taskID,
			Subject:   "Prompt from the user",
			Content:   wrapped,
		})
		if err == nil {
			return fmt.Sprintf("Prompt queued for %s (%s); it reads queued mail at its next step.", label, taskID), nil
		}
		current := info
		if found, ok := h.tasks.Get(taskID); ok {
			current = found.GetStatus()
		}
		if current.Status == task.StatusRunning || (!errors.Is(err, mail.ErrInboxClosing) && !errors.Is(err, mail.ErrNoRecipient)) {
			return "", fmt.Errorf("could not queue prompt: %w", err)
		}
		info = current
	}
	if info.Status == task.StatusStopped || info.Status == task.StatusKilled {
		return "", fmt.Errorf("subagent %s was deliberately stopped and cannot be prompted; start a new agent instead", taskID)
	}
	if !task.RecoveryBudgetAvailable(info.Attempts) {
		return "", fmt.Errorf("subagent %s exhausted its corrective recovery budget; inspect existing results instead", taskID)
	}
	if h.agentExecutor == nil {
		return "", errors.New("agent executor unavailable")
	}
	executor := h.agentExecutor
	go func() {
		_, err := executor.RunBackground(tool.AgentExecRequest{
			ResumeTaskID:     taskID,
			ResumeAttempt:    info.Attempt,
			Prompt:           wrapped,
			Background:       true,
			ParentToolCallID: "",
		})
		h.engine.Update(func() {
			if err != nil {
				h.addNotice(chat.NoticeError, fmt.Sprintf("Subagent %s continuation failed: %v", taskID, err))
				return
			}
			h.addNotice(chat.NoticeSuccess, fmt.Sprintf("Subagent %s (%s) continued in background; completion will be reported.", label, taskID))
			if h.activeTaskViewer != nil && h.activeTaskViewerBuild != nil {
				h.activeTaskViewer.Reload(h.activeTaskViewerBuild())
			}
			if h.engine != nil {
				h.engine.RequestRender()
			}
		})
	}()
	return fmt.Sprintf("Continuing %s (%s) in background.", label, taskID), nil
}

type hostAgentTreeHandler struct{ host *Host }

func (h hostAgentTreeHandler) AgentTreeCreated(info task.TaskInfo) {
	if h.host == nil || h.host.engine == nil {
		return
	}
	h.host.engine.Update(func() { h.host.addSubagentTreeNotice(info) })
}

func (h hostAgentTreeHandler) AgentTreeCompleted(info task.TaskInfo) {
	if h.host == nil || h.host.engine == nil {
		return
	}
	h.host.engine.Update(func() { h.host.completeSubagentTreeNotice(info) })
}

func (h *Host) subagentSessionMatches(info task.TaskInfo) bool {
	if h.session == nil {
		return false
	}
	return info.ParentSessionID == "" || info.ParentSessionID == h.session.ID()
}

func (h *Host) subagentTreePrefix(info task.TaskInfo) string {
	if info.ParentAgentTaskID == "" {
		return ""
	}
	tasks := h.subagentTasks()
	byID := make(map[string]task.TaskInfo, len(tasks))
	children := make(map[string][]task.TaskInfo)
	for _, t := range tasks {
		byID[t.ID] = t
		if t.ParentAgentTaskID != "" {
			children[t.ParentAgentTaskID] = append(children[t.ParentAgentTaskID], t)
		}
	}
	for id := range children {
		list := children[id]
		sort.SliceStable(list, func(i, j int) bool {
			if !list[i].StartTime.Equal(list[j].StartTime) {
				return list[i].StartTime.Before(list[j].StartTime)
			}
			return list[i].ID < list[j].ID
		})
		children[id] = list
	}
	var chain []task.TaskInfo
	cur := info
	seen := map[string]bool{}
	for {
		if seen[cur.ID] {
			break
		}
		seen[cur.ID] = true
		chain = append([]task.TaskInfo{cur}, chain...)
		if cur.ParentAgentTaskID == "" {
			break
		}
		parent, ok := byID[cur.ParentAgentTaskID]
		if !ok {
			break
		}
		cur = parent
	}
	if len(chain) < 2 {
		return "├─ "
	}
	prefix := ""
	for i := 0; i < len(chain)-1; i++ {
		node := chain[i]
		if node.ParentAgentTaskID == "" {
			continue
		}
		sibs := children[node.ParentAgentTaskID]
		if len(sibs) > 0 && sibs[len(sibs)-1].ID == node.ID {
			prefix += "   "
		} else {
			prefix += "│  "
		}
	}
	target := chain[len(chain)-1]
	sibs := children[target.ParentAgentTaskID]
	if len(sibs) == 0 || sibs[len(sibs)-1].ID == target.ID {
		prefix += "└─ "
	} else {
		prefix += "├─ "
	}
	return prefix
}

func subagentNoticeText(prefix string, info task.TaskInfo) string {
	label := subagentLabel(info)
	parts := []string{prefix + label}
	if info.AgentName != "" && !strings.EqualFold(info.AgentName, label) {
		parts = append(parts, info.AgentName)
	}
	status := string(info.Status)
	if info.Status == task.StatusRunning {
		if d := subagentDuration(info); d >= time.Second {
			status += fmt.Sprintf(" %.0fs", d.Seconds())
		}
	}
	parts = append(parts, status)
	return strings.Join(parts, " · ")
}

func (h *Host) addSubagentTreeNotice(info task.TaskInfo) {
	if !h.subagentSessionMatches(info) {
		return
	}
	if h.subagentNotices == nil {
		h.subagentNotices = make(map[string]*chat.Notice)
	}
	if _, exists := h.subagentNotices[info.ID]; exists {
		return
	}
	notice := h.addNotice(chat.NoticeInfo, subagentNoticeText(h.subagentTreePrefix(info), info))
	h.subagentNotices[info.ID] = notice
}

func (h *Host) completeSubagentTreeNotice(info task.TaskInfo) {
	if !h.subagentSessionMatches(info) {
		return
	}
	notice := h.subagentNotices[info.ID]
	if notice == nil {
		h.addSubagentTreeNotice(info)
		notice = h.subagentNotices[info.ID]
	}
	if notice == nil {
		return
	}
	kind := chat.NoticeSuccess
	switch info.Status {
	case task.StatusFailed:
		kind = chat.NoticeError
	case task.StatusStopped, task.StatusKilled:
		kind = chat.NoticeWarning
	}
	h.updateNotice(notice, kind, subagentNoticeText(h.subagentTreePrefix(info), info))
}
