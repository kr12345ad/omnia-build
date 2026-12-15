package tuilegacy

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
)

func (m *model) shouldNudgeUltrawork(result core.Result) bool {
	if m.env.OperationMode != setting.ModeUltrawork || m.env.Ultrawork == nil || !m.env.Ultrawork.Active() {
		return false
	}
	if result.StopReason != core.StopEndTurn {
		return false
	}
	if m.env.Ultrawork.Launched() >= tool.UltraworkMinSubagents {
		return false
	}
	if m.ultraworkNudges >= tool.UltraworkMaxNudges {
		return false
	}
	return !m.disabledTools()[tool.ToolAgent]
}

func (m *model) nudgeUltrawork() tea.Cmd {
	if m.features.Agent == nil || !m.features.Agent.Active() {
		return nil
	}
	launched := m.env.Ultrawork.Launched()
	m.ultraworkNudges++
	m.conv.AddNotice(fmt.Sprintf("ultrawork: %d/%d subagents launched for this task; continuing.",
		launched, tool.UltraworkMinSubagents))
	return m.sendToAgent(pendingMessage{
		Message:   core.UserMessage(tool.UltraworkNudge(launched), nil),
		Synthetic: true,
	})
}
