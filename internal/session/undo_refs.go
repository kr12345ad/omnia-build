package session

import (
	"slices"

	"github.com/genai-io/san/internal/tool/toolresult"
)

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

// RedoHeadsFromHistory reconstructs the redo stack for a session whose latest
// branch.switch events moved backward along an ancestor chain (from /undo),
// including after a process restart. The result is ordered for LIFO popping:
// the last element is the first head to restore. Branch switches that moved
// forward (such as a previous /redo) or followed later activity do not qualify.
func RedoHeadsFromHistory(events []Event, tree Tree) []uint64 {
	type transition struct{ from, to uint64 }
	var transitions []transition
	var active uint64
	for _, event := range events {
		if event.Seq == 1 {
			active = event.Seq
			continue
		}
		if event.Type == EventBranchSwitch {
			payload, ok := event.Payload.(*BranchSwitchPayload)
			if !ok {
				continue
			}
			transitions = append(transitions, transition{from: active, to: payload.Head})
			active = payload.Head
			continue
		}
		if event.Parent == 0 {
			// Detached inference.finish does not move the active head.
			continue
		}
		active = event.Seq
	}
	current := tree.Head()
	if active != current {
		return nil
	}
	var chain []uint64
	target := current
	for i := len(transitions) - 1; i >= 0; i-- {
		tr := transitions[i]
		if tr.to != target || tr.from == 0 || tr.from == tr.to {
			break
		}
		if _, ok := tree.nodes[tr.from]; !ok {
			break
		}
		if tree.CommonAncestor(tr.from, target) != target {
			break
		}
		chain = append(chain, tr.from)
		target = tr.from
	}
	// chain is in redo execution order (first to restore); our stack pops from
	// the end, so reverse it.
	slices.Reverse(chain)
	return chain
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
