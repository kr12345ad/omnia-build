package tuilegacy

import (
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/runtime/reminder"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
)

func TestApplyModePermissionsTogglesUltraworkFanoutGate(t *testing.T) {
	e := env{SessionPermissions: setting.NewSessionPermissions(), Ultrawork: tool.NewUltraworkState()}
	e.OperationMode = setting.ModeUltrawork
	e.ApplyModePermissions("/workspace")
	if !e.Ultrawork.Active() {
		t.Fatal("Ultrawork mode did not activate the fan-out gate")
	}
	if got := e.SessionMode(); got != "ultrawork" {
		t.Fatalf("SessionMode() = %q, want ultrawork", got)
	}
	if d := (&setting.Data{}).HasPermissionToUseTool("Bash", map[string]any{"command": "git push --force origin main"}, e.SessionPermissions); d.Behavior != perm.Permit {
		t.Fatalf("Ultrawork lost YOLO permissions: %+v", d)
	}
	e.OperationMode = setting.ModeNormal
	e.ApplyModePermissions("/workspace")
	if e.Ultrawork.Active() {
		t.Fatal("leaving Ultrawork did not disable the fan-out gate")
	}
}

func TestLegacyUltraworkNudgeGateAndDirective(t *testing.T) {
	m := &model{}
	m.env.OperationMode = setting.ModeUltrawork
	m.env.Ultrawork = tool.NewUltraworkState()
	m.env.Ultrawork.SetActive(true)
	m.features.Reminder = reminder.NewQueue()
	// attachPendingReminders consults the disabled-tool set; an empty settings
	// service and registry keep Agent enabled.
	m.features.Setting = setting.New(setting.NewData())
	m.features.Tool = nil
	msg := m.attachPendingReminders(core.UserMessage("fix it", nil))
	if !strings.Contains(msg.Text(), "ULTRAWORK MODE ACTIVE") || !strings.Contains(msg.Text(), `source="ultrawork"`) {
		t.Fatalf("legacy reminder missing directive:\n%s", msg.Text())
	}
	if !m.shouldNudgeUltrawork(core.Result{StopReason: core.StopEndTurn}) {
		t.Fatal("legacy ultrawork should nudge early finish")
	}
	m.env.Ultrawork.ReserveLaunch()
	m.env.Ultrawork.ReserveLaunch()
	m.env.Ultrawork.ReserveLaunch()
	m.env.Ultrawork.ReserveLaunch()
	if m.shouldNudgeUltrawork(core.Result{StopReason: core.StopEndTurn}) {
		t.Fatal("legacy ultrawork nudged after 4 launches")
	}
}
