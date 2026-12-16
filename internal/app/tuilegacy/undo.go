package tuilegacy

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/genai-io/san/internal/snapshot"
)

// undoCommand reverts the most recent user turn on the active branch and
// reports the number of removed messages above the composer.
func (m *model) undoCommand() (string, tea.Cmd) {
	if m.conv.Stream.Active || m.pendingCompaction != nil || m.pendingBranchSummary != nil {
		return "Wait for the current turn to finish before using /undo.", nil
	}
	opened, err := m.openCurrentSession()
	if err != nil {
		return "Unable to access session: " + err.Error(), nil
	}
	if opened == nil {
		return "No messages to revert.", nil
	}
	from := opened.Head()
	tree := opened.Tree()
	target, reverted, ok := tree.UndoTarget()
	if !ok {
		return "No messages to revert.", nil
	}
	callIDs := tree.AbandonedToolCallIDs(from, target)
	var rollback snapshot.RollbackResult
	if len(callIDs) > 0 {
		snap := opened.Snapshot()
		workspace := snap.Identity().InitialCWD
		if workspace == "" {
			workspace = m.env.CWD
		}
		if tracker := snapshot.TrackerForSession(opened.Path(), workspace); tracker != nil {
			reversed := make([]string, len(callIDs))
			for i := range callIDs {
				reversed[len(callIDs)-1-i] = callIDs[i]
			}
			rollback, _ = tracker.Rollback(reversed)
		}
	}
	if err := opened.SwitchBranch(context.Background(), target); err != nil {
		return "Undo failed: " + err.Error(), nil
	}
	proj := opened.Snapshot()
	active := proj.Messages()
	if m.features.Agent != nil {
		m.features.Agent.SetMessages(active)
	}
	if m.features.Reminder != nil {
		m.features.Reminder.RestoreHistory(active)
	}
	if m.features.SessionStore != nil {
		m.conv.Messages = m.features.SessionStore.ChatRows(proj)
	}
	m.conv.CommittedCount = 0
	if m.features.Tracker != nil {
		m.features.Tracker.Reset()
		if st := proj.State(); st.Todos != nil {
			m.features.Tracker.Import(*st.Todos)
		}
	}
	m.env.ResetContextDisplay()
	if len(rollback.Restored) > 0 {
		shown := rollback.Restored
		if len(shown) > 4 {
			shown = shown[:4]
		}
		m.conv.AddNotice(fmt.Sprintf("Restored %d file(s): %s", len(rollback.Restored), strings.Join(shown, ", ")))
	}
	if rollback.Err != nil {
		m.conv.AddNotice("Some files could not be rolled back: " + rollback.Err.Error())
	}
	if reverted == 1 {
		m.conv.AddNotice("1 message reverted")
	} else {
		m.conv.AddNotice(fmt.Sprintf("%d messages reverted", reverted))
	}
	return "", m.clearScrollback(nil)
}
