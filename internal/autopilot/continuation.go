package autopilot

import (
	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/setting"
)

// Continuation is a snapshot of the mission policy and its consumed budget.
type Continuation struct {
	Config  setting.AutoPilotSettings
	Engaged bool
	Used    int
}

func (c Continuation) spent() bool {
	// NO HUMAN NEEDED mode has no budget to hand back: the mission ends when
	// the judge finishes it, not when a counter expires.
	if c.Config.Autonomous {
		return false
	}
	return !c.Config.ContinuationsUnlimited() && c.Used >= c.Config.ResolvedMaxContinuations()
}

func (c Continuation) driving() bool { return c.Engaged && c.Config.Steers.TurnEnd }

type Disposition int

const (
	Ignore Disposition = iota
	Decide
	Pause
	BudgetHandback
)

func (c Continuation) TurnEnd(reason core.StopReason) (Disposition, string) {
	if c.Config.MissionState != setting.MissionRunning {
		return Ignore, ""
	}
	resumable, situation := StopEvidence(reason)
	if !c.driving() {
		return Pause, ""
	}
	if !resumable {
		// A user interrupt (Esc/Ctrl-C) always stops the driving. Any other
		// non-resumable stop is the agent's problem to recover from: in
		// autonomous mode the judge reassesses instead of handing back.
		if c.Config.Autonomous && reason != core.StopCanceled {
			return Decide, "the previous turn ended without finishing (" + string(reason) + "); inspect any partial effects, then continue toward the mission"
		}
		return Pause, ""
	}
	if c.spent() {
		return BudgetHandback, ""
	}
	return Decide, situation
}

// A kick opens a mission; it is not a turn-end steer.
func (c Continuation) CanKick() bool { return c.Engaged && !c.spent() }

func (c Continuation) Recovery(attempts int) Disposition {
	if !c.driving() || c.Config.MissionState != setting.MissionRunning {
		return Ignore
	}
	if c.Config.Autonomous {
		// No human is coming to look at the failure: the judge reassesses
		// every time and chooses a pivot or a finish.
		return Decide
	}
	// Bound consecutive failures even when the continuation budget is unlimited.
	const maxRecoveries = 3
	if attempts >= maxRecoveries || c.spent() {
		return Pause
	}
	return Decide
}

func (c Continuation) StartBudget() (used int, resuming bool) {
	if c.Config.MissionState != setting.MissionPaused {
		return 0, false
	}
	if c.spent() {
		return 0, true
	}
	return c.Used, true
}
