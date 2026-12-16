package session

import "github.com/genai-io/san/internal/tool/toolresult"

// ToolCallIDs extracts tool call IDs referenced by message and tool-finish
// events in chronological first-seen order.
func ToolCallIDs(events []Event) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, event := range events {
		switch payload := event.Payload.(type) {
		case *MessageAppendPayload:
			for _, msg := range payload.Messages {
				for _, call := range msg.ToolCalls() {
					add(call.ID)
				}
				for _, result := range msg.ToolResults() {
					add(result.ToolCallID)
				}
			}
		case *ToolFinishPayload:
			add(payload.CallID)
		}
	}
	return ids
}

// ChildSessionReferences extracts child session IDs and background task IDs
// recorded by Agent tool finish events in order.
func ChildSessionReferences(events []Event) (sessionIDs, taskIDs []string) {
	seenSessions, seenTasks := map[string]bool{}, map[string]bool{}
	addSession := func(id string) {
		if id == "" || seenSessions[id] {
			return
		}
		seenSessions[id] = true
		sessionIDs = append(sessionIDs, id)
	}
	addTask := func(id string) {
		if id == "" || seenTasks[id] {
			return
		}
		seenTasks[id] = true
		taskIDs = append(taskIDs, id)
	}
	for _, event := range events {
		payload, ok := event.Payload.(*ToolFinishPayload)
		if !ok {
			continue
		}
		addSession(payload.ChildSession)
		if len(payload.Details) == 0 {
			continue
		}
		if details, ok := displayToolDetails(payload.Details).(toolresult.AgentDetails); ok {
			addSession(details.Identity.SessionID)
			addTask(details.TaskID)
		}
	}
	return sessionIDs, taskIDs
}
