package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/llm"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
)

func TestUltraworkModeCyclesAfterYOLOAndWiresRuntime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, ht := newTestHost(t, 140, 30)
	h.provider = &stubProvider{name: "fake"}
	h.currentModel = &llm.CurrentModelInfo{Provider: "fake", ModelID: "fake-model"}
	h.mode = setting.ModeBypassPermissions
	h.modeHintAt = time.Now().Add(time.Minute)
	h.syncUltraworkState()

	h.CycleOperationMode()
	if h.mode != setting.ModeUltrawork {
		t.Fatalf("YOLO -> %v, want Ultrawork", h.mode)
	}
	if !h.ultrawork.Active() {
		t.Fatal("entering Ultrawork did not enable the fan-out gate")
	}
	if h.sessionPerms.CurrentMode() != setting.ModeUltrawork {
		t.Fatalf("session mode = %v, want Ultrawork", h.sessionPerms.CurrentMode())
	}
	settings := &setting.Data{}
	if d := settings.HasPermissionToUseTool("Bash", map[string]any{"command": "git push --force origin main"}, h.sessionPerms); d.Behavior != perm.Permit {
		t.Fatalf("ultrawork should retain YOLO permissions: %+v", d)
	}
	if params := h.buildRuntimeParams(); params.Ultrawork != h.ultrawork {
		t.Fatal("runtime BuildParams did not receive the ultrawork state")
	}
	h.refreshStatus()
	h.Engine().RequestRender()
	h.Engine().RenderNow()
	screen := strings.Join(ht.ScreenLines(), "\n")
	if !strings.Contains(screen, "⏵⏵⏵ ultrawork") {
		t.Fatalf("status bar missing triple-arrow ultrawork badge:\n%s", screen)
	}

	h.CycleOperationMode()
	if h.mode != setting.ModeNormal || h.ultrawork.Active() {
		t.Fatalf("Ultrawork -> %v (active=%v), want Normal/inactive", h.mode, h.ultrawork.Active())
	}
}

func TestUltraworkDirectiveTaskResetAndNudgeGate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h, _ := newTestHost(t, 120, 30)
	h.mode = setting.ModeUltrawork
	h.ultrawork.SetActive(true)
	h.ultrawork.Reset()

	msg := h.attachUltraworkDirective(core.UserMessage("fix the bug", nil))
	text := msg.Text()
	if !strings.Contains(text, "ULTRAWORK MODE ACTIVE") || !strings.Contains(text, `source="ultrawork"`) {
		t.Fatalf("directive not attached:\n%s", text)
	}

	// Gate is active and the task has not launched any subagents yet.
	if !h.shouldNudgeUltrawork(core.Result{StopReason: core.StopEndTurn}) {
		t.Fatal("clean early finish should trigger an ultrawork nudge")
	}
	if h.shouldNudgeUltrawork(core.Result{StopReason: core.StopCanceled}) {
		t.Fatal("cancelled turn must not trigger an ultrawork nudge")
	}
	for range tool.UltraworkMinSubagents {
		managed, ok := h.ultrawork.ReserveLaunch()
		if !managed || !ok {
			t.Fatal("reserve failed")
		}
	}
	if h.shouldNudgeUltrawork(core.Result{StopReason: core.StopEndTurn}) {
		t.Fatal("turn with 4 launches should not be nudged")
	}
	// A new user task gets a fresh 4-8 budget.
	h.beginUltraworkTask()
	if h.ultrawork.Launched() != 0 {
		t.Fatalf("new task did not reset launched count: %d", h.ultrawork.Launched())
	}
}
