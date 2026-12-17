package task

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LoadAgentTaskLogs reconstructs finished agent task snapshots from the
// append-only task logs in dir. Logs without a task.started agent record or
// non-agent logs are ignored. These snapshots let /subagents list completed
// subagents from earlier processes; live tasks in a RunSet take precedence.
func LoadAgentTaskLogs(dir string) []TaskInfo {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []TaskInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		if info, ok := readAgentTaskLog(filepath.Join(dir, entry.Name())); ok {
			out = append(out, info)
		}
	}
	return out
}

func readAgentTaskLog(path string) (TaskInfo, bool) {
	file, err := os.Open(path)
	if err != nil {
		return TaskInfo{}, false
	}
	defer file.Close()

	info := TaskInfo{
		ID:         strings.TrimSuffix(filepath.Base(path), ".log"),
		Type:       TaskTypeAgent,
		OutputFile: path,
	}
	seenAgent := false
	var startTime, endTime time.Time
	var attempts []AttemptInfo
	var currentAttempt AttemptInfo
	var lastContent string

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var record outputRecord
		if json.Unmarshal(scanner.Bytes(), &record) != nil {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, record.Timestamp)
		switch record.Event {
		case "task.started":
			if record.TaskType != "" && record.TaskType != string(TaskTypeAgent) {
				return TaskInfo{}, false
			}
			seenAgent = true
			info.Type = TaskTypeAgent
			info.Description = record.Description
			if record.Metadata != nil {
				if name, ok := record.Metadata["agent_name"].(string); ok && strings.TrimSpace(name) != "" {
					info.AgentName = name
				}
			}
			if !ts.IsZero() {
				startTime = ts
				endTime = time.Time{}
			}
			currentAttempt = AttemptInfo{Attempt: 1, Status: StatusRunning, StartTime: ts}
			info.Status = StatusRunning
			info.Error = ""
		case "agent.identity":
			if !seenAgent {
				continue
			}
			if record.Metadata != nil {
				if id, ok := record.Metadata["agent_id"].(string); ok {
					info.AgentSessionID = id
				}
				if name, ok := record.Metadata["agent_name"].(string); ok && strings.TrimSpace(name) != "" {
					info.AgentName = name
				}
			}
		case "agent.permissions":
			if !seenAgent || record.Metadata == nil {
				continue
			}
			if mode, ok := record.Metadata["mode"].(string); ok {
				info.PermissionMode = mode
			}
		case "task.output":
			if !seenAgent {
				continue
			}
			lastContent = record.Content
		case "task.completed":
			if !seenAgent {
				continue
			}
			status := parseTaskStatus(record.Status)
			if status == "" {
				status = StatusCompleted
			}
			if record.Metadata != nil {
				if errText, ok := record.Metadata["error"].(string); ok {
					info.Error = errText
				}
				if attempt, ok := record.Metadata["attempt"].(float64); ok && attempt > 0 {
					currentAttempt.Attempt = int(attempt)
				}
			}
			if !ts.IsZero() {
				endTime = ts
			}
			currentAttempt.Status = status
			currentAttempt.EndTime = endTime
			currentAttempt.Error = info.Error
			currentAttempt.Output = lastContent
			attempts = append(attempts, currentAttempt)
			info.Status = status
			info.Attempt = currentAttempt.Attempt
		}
	}
	if !seenAgent {
		return TaskInfo{}, false
	}
	if info.Status == "" || info.Status == StatusRunning {
		// No terminal record remains in the log (for example the process was
		// killed before writing one). Show it as stopped rather than running.
		info.Status = StatusStopped
		if info.Error == "" {
			info.Error = "interrupted"
		}
		if currentAttempt.StartTime.IsZero() {
			currentAttempt.StartTime = startTime
		}
		currentAttempt.Status = info.Status
		currentAttempt.Error = info.Error
		currentAttempt.EndTime = endTime
		if endTime.IsZero() {
			endTime = startTime
		}
	}
	info.StartTime = startTime
	info.EndTime = endTime
	info.Attempts = attempts
	if info.Attempt <= 0 {
		info.Attempt = 1
	}
	if lastContent != "" {
		content := lastContent
		if len(content) > 64*1024 {
			content = content[:64*1024]
		}
		info.Result = content
		info.Output = content
	}
	return info, true
}

func parseTaskStatus(status string) TaskStatus {
	switch TaskStatus(status) {
	case StatusRunning, StatusCompleted, StatusFailed, StatusStopped, StatusKilled:
		return TaskStatus(status)
	default:
		return ""
	}
}
