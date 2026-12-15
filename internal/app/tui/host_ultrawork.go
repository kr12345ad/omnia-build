package tui

import (
	"fmt"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/runtime"
	"github.com/genai-io/san/internal/runtime/reminder"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
)

// syncUltraworkState updates the shared fan-out gate after any mode change.
func (h *Host) syncUltraworkState() {
	active := h.mode == setting.ModeUltrawork && (h.settings == nil || h.settings.AllowBypass())
	if h.ultrawork != nil {
		h.ultrawork.SetActive(active)
	}
	h.ultraworkNudges = 0
}

// beginUltraworkTask starts a fresh 4-8 subagent budget for one user task.
func (h *Host) beginUltraworkTask() {
	if h.mode != setting.ModeUltrawork || h.ultrawork == nil || !h.ultrawork.Active() {
		return
	}
	h.ultrawork.Reset()
	h.ultraworkNudges = 0
}

// attachUltraworkDirective adds the mandatory orchestration reminder to a
// task while ultrawork mode is active.
func (h *Host) attachUltraworkDirective(msg core.Message) core.Message {
	if h.ultrawork == nil || !h.ultrawork.Active() || h.effectiveDisabledTools()[tool.ToolAgent] {
		return msg
	}
	msg.Content = reminder.AppendBlocks(msg.Content,
		reminder.WrapWithSource(tool.UltraworkDirective(), reminder.ProviderUltrawork))
	return msg
}

// shouldNudgeUltrawork reports whether a clean turn ended before the minimum
// four subagents launched.
func (h *Host) shouldNudgeUltrawork(result core.Result) bool {
	if h.mode != setting.ModeUltrawork || h.ultrawork == nil || !h.ultrawork.Active() {
		return false
	}
	if result.StopReason != core.StopEndTurn {
		return false
	}
	if h.ultrawork.Launched() >= tool.UltraworkMinSubagents {
		return false
	}
	if h.ultraworkNudges >= tool.UltraworkMaxNudges {
		return false
	}
	return !h.effectiveDisabledTools()[tool.ToolAgent]
}

// nudgeUltrawork continues the same task with a corrective hidden input so the
// model must launch the remaining required subagents.
func (h *Host) nudgeUltrawork() bool {
	if h.runtime == nil || !h.runtime.Active() {
		return false
	}
	launched := h.ultrawork.Launched()
	remaining := max(tool.UltraworkMinSubagents-launched, 0)
	msg := core.UserMessage(tool.UltraworkNudge(launched), nil)
	if err := h.runtime.SendInput(runtime.PendingInput{
		Message:   msg,
		Synthetic: true,
	}); err != nil {
		return false
	}
	h.ultraworkNudges++
	h.streaming = true
	h.lastFailedAssistant = nil
	h.layout.Wait.Start(fmt.Sprintf("ultrawork: requesting %d more subagent(s)…", remaining))
	h.addNotice(chat.NoticeInfo, fmt.Sprintf("ultrawork: %d/%d subagents launched for this task; continuing.",
		launched, tool.UltraworkMinSubagents))
	h.refreshStatus()
	h.engine.RequestRender()
	return true
}
