package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/task"
)

// taskOutputsDir returns the persisted task-log directory for a session.
func (h *Host) taskOutputsDir(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return ""
	}
	listID := setting.Getenv("TASK_LIST_ID")
	if listID == "" {
		listID = sessionID
	}
	return filepath.Join(task.ListDir(homeDir, listID), "outputs")
}

// historicalSubagentTasks loads finished subagents from persisted task logs
// and child sessions so /subagents keeps showing completed work after a
// restart or resume. IDs already present in seen (live RunSet tasks) are
// skipped.
func (h *Host) historicalSubagentTasks(seen map[string]bool) []task.TaskInfo {
	if h.session == nil {
		return nil
	}
	sessionID := h.session.ID()
	if seen == nil {
		seen = map[string]bool{}
	}
	childByTask := map[string]session.Overview{}
	var children []session.Overview
	if h.sessions != nil {
		page, err := h.sessions.List(context.Background(), session.ListQuery{
			Parent: sessionID,
			All:    true,
			Limit:  200,
		})
		if err == nil {
			for _, item := range page.Items {
				if item.Err != nil || item.SessionID == "" {
					continue
				}
				ov := item.Overview
				if ov.AgentID != "" && ov.AgentID != "main" {
					childByTask[ov.AgentID] = ov
				}
				if ov.Messages > 0 {
					children = append(children, ov)
				}
			}
		}
	}

	var out []task.TaskInfo
	for _, info := range task.LoadAgentTaskLogs(h.taskOutputsDir(sessionID)) {
		if info.ID == "" || seen[info.ID] {
			continue
		}
		info.ParentSessionID = sessionID
		if ov, ok := childByTask[info.ID]; ok {
			if info.AgentSessionID == "" {
				info.AgentSessionID = ov.SessionID
			}
			if strings.TrimSpace(info.Description) == "" {
				info.Description = subagentOverviewLabel(ov)
			}
		}
		if strings.TrimSpace(info.Description) == "" {
			if info.AgentSessionID != "" {
				info.Description = info.AgentSessionID
			} else {
				info.Description = "Subagent"
			}
		}
		seen[info.ID] = true
		out = append(out, info)
	}

	for _, ov := range children {
		id := ov.AgentID
		if id == "" || id == "main" {
			id = ov.SessionID
		}
		if seen[id] || seen[ov.SessionID] {
			continue
		}
		description := subagentOverviewLabel(ov)
		start := time.UnixMilli(ov.CreatedAt)
		end := time.UnixMilli(ov.LastActive)
		if end.Before(start) {
			end = start
		}
		info := task.TaskInfo{
			ID:              id,
			Type:            task.TaskTypeAgent,
			Description:     description,
			Status:          task.StatusCompleted,
			ParentSessionID: sessionID,
			AgentSessionID:  ov.SessionID,
			StartTime:       start,
			EndTime:         end,
			Attempt:         1,
		}
		seen[id] = true
		out = append(out, info)
	}
	return out
}

func subagentOverviewLabel(ov session.Overview) string {
	if title := strings.TrimSpace(ov.Title); title != "" {
		return title
	}
	if prompt := strings.TrimSpace(ov.LastPrompt); prompt != "" {
		return prompt
	}
	return "Subagent"
}

// subagentInfo resolves one subagent by task ID from the live RunSet first,
// then from persisted task logs and child sessions.
func (h *Host) subagentInfo(taskID string) (task.TaskInfo, bool) {
	if h.tasks != nil {
		if bg, ok := h.tasks.Get(taskID); ok && bg.GetType() == task.TaskTypeAgent {
			return bg.GetStatus(), true
		}
	}
	for _, info := range h.historicalSubagentTasks(nil) {
		if info.ID == taskID {
			return info, true
		}
	}
	return task.TaskInfo{}, false
}
