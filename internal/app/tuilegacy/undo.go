package tuilegacy

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/genai-io/san/internal/session"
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
	if from != target {
		if m.redoSessionID != opened.ID() {
			m.redoHeads = nil
			m.redoSessionID = opened.ID()
		}
		m.redoHeads = append(m.redoHeads, from)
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

// redoCommand returns to the branch head left by the most recent /undo and
// restores the file changes reverted with it.
func (m *model) redoCommand() (string, tea.Cmd) {
	if m.conv.Stream.Active || m.pendingCompaction != nil || m.pendingBranchSummary != nil {
		return "Wait for the current turn to finish before using /redo.", nil
	}
	opened, err := m.openCurrentSession()
	if err != nil {
		return "Unable to access session: " + err.Error(), nil
	}
	if opened == nil {
		return "Nothing to redo.", nil
	}
	if len(m.redoHeads) == 0 || (m.redoSessionID != "" && m.redoSessionID != opened.ID()) {
		snap := opened.Snapshot()
		if derived := session.RedoHeadsFromHistory(snap.Events(), opened.Tree()); len(derived) > 0 {
			m.redoHeads = derived
			m.redoSessionID = opened.ID()
		} else {
			m.redoHeads = nil
			m.redoSessionID = ""
			return "Nothing to redo.", nil
		}
	}
	redoHead := m.redoHeads[len(m.redoHeads)-1]
	current := opened.Head()
	tree := opened.Tree()
	if redoHead == 0 || redoHead == current {
		return "Nothing to redo.", nil
	}
	if _, ok := tree.Node(redoHead); !ok || tree.CommonAncestor(redoHead, current) != current {
		m.redoHeads = m.redoHeads[:len(m.redoHeads)-1]
		return "Nothing to redo.", nil
	}
	old := opened.Snapshot()
	oldCount := len(old.Messages())
	callIDs := session.ToolCallIDs(tree.Abandoned(redoHead, current))
	var redo snapshot.RollbackResult
	if len(callIDs) > 0 {
		workspace := old.Identity().InitialCWD
		if workspace == "" {
			workspace = m.env.CWD
		}
		if tracker := snapshot.TrackerForSession(opened.Path(), workspace); tracker != nil {
			redo, _ = tracker.Redo(callIDs)
		}
	}
	if err := opened.SwitchBranch(context.Background(), redoHead); err != nil {
		return "Redo failed: " + err.Error(), nil
	}
	m.redoHeads = m.redoHeads[:len(m.redoHeads)-1]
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
	if len(redo.Restored) > 0 {
		shown := redo.Restored
		if len(shown) > 4 {
			shown = shown[:4]
		}
		m.conv.AddNotice(fmt.Sprintf("Restored %d file(s): %s", len(redo.Restored), strings.Join(shown, ", ")))
	}
	if redo.Err != nil {
		m.conv.AddNotice("Some files could not be restored: " + redo.Err.Error())
	}
	restored := len(active) - oldCount
	if restored < 0 {
		restored = 0
	}
	if restored == 1 {
		m.conv.AddNotice("1 message restored")
	} else {
		m.conv.AddNotice(fmt.Sprintf("%d messages restored", restored))
	}
	return "", m.clearScrollback(nil)
}
