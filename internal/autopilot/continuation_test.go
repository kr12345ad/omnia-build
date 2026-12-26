package autopilot

import (
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/setting"
)

func TestContinuationGates(t *testing.T) {
	const running = setting.MissionRunning
	for _, tc := range []struct {
		name                  string
		state                 setting.MissionState
		engaged, turnEnd      bool
		limit, used, attempts int
		stop                  core.StopReason
		turn, recovery        Disposition
		kick                  bool
	}{
		{"last available", running, true, true, 2, 1, 2, core.StopMaxSteps, Decide, Decide, true},
		{"exact cap", running, true, true, 2, 2, 0, core.StopEndTurn, BudgetHandback, Pause, false},
		{"unset cap keeps going", running, true, true, 0, 500, 0, core.StopEndTurn, Decide, Decide, true},
		{"unlimited but out of retries", running, true, true, -1, 100, 3, core.StopEndTurn, Decide, Pause, true},
		{"unknown stop before budget", running, true, true, 1, 1, 0, "unknown", Pause, Pause, false},
		{"steer disabled before budget", running, true, false, 1, 1, 0, core.StopEndTurn, Pause, Ignore, false},
		{"kick ignores steer and paused state", setting.MissionPaused, true, false, 2, 1, 0, core.StopEndTurn, Ignore, Ignore, true},
		{"mode disabled", running, false, true, 1, 0, 0, core.StopEndTurn, Pause, Ignore, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Continuation{Config: setting.AutoPilotSettings{MissionState: tc.state, MaxContinuations: tc.limit}, Engaged: tc.engaged, Used: tc.used}
			c.Config.Steers.TurnEnd = tc.turnEnd
			got, situation := c.TurnEnd(tc.stop)
			if got != tc.turn || (situation != "") != (tc.stop == core.StopMaxSteps) {
				t.Errorf("TurnEnd = (%v,%q), want %v", got, situation, tc.turn)
			}
			if got := c.Recovery(tc.attempts); got != tc.recovery {
				t.Errorf("Recovery = %v, want %v", got, tc.recovery)
			}
			if got := c.CanKick(); got != tc.kick {
				t.Errorf("CanKick = %v, want %v", got, tc.kick)
			}
		})
	}
}

// Autonomous (NO HUMAN NEEDED) never hands back: the continuation cap and
// the recovery bound do not apply, and a non-resumable stop is reassessed
// by the judge instead of pausing — except a user interrupt, which always
// stops the driving.
func TestContinuationAutonomousNeverHandsBack(t *testing.T) {
	cfg := setting.AutoPilotSettings{MissionState: setting.MissionRunning, MaxContinuations: 2, Autonomous: true}
	cfg.Steers.TurnEnd = true
	c := Continuation{Config: cfg, Engaged: true, Used: 500}

	if got, _ := c.TurnEnd(core.StopEndTurn); got != Decide {
		t.Errorf("TurnEnd over cap = %v, want Decide", got)
	}
	if !c.CanKick() {
		t.Error("CanKick = false over cap, want true")
	}
	if got := c.Recovery(99); got != Decide {
		t.Errorf("Recovery after 99 failures = %v, want Decide", got)
	}
	if got, situation := c.TurnEnd(core.StopHook); got != Decide || situation == "" {
		t.Errorf("TurnEnd(hook stop) = (%v,%q), want a Decide with reassessment detail", got, situation)
	}
	if got, _ := c.TurnEnd(core.StopCanceled); got != Pause {
		t.Errorf("TurnEnd(canceled) = %v, want Pause (user interrupt always wins)", got)
	}
	// A finite hand-set cap still does not apply while autonomous.
	cfg.MaxContinuations = 1
	c.Config = cfg
	if got := c.Recovery(99); got != Decide {
		t.Errorf("Recovery with finite cap = %v, want Decide", got)
	}
}

func TestStartBudget(t *testing.T) {
	for _, tc := range []struct {
		name              string
		state             setting.MissionState
		limit, used, want int
		resume            bool
	}{
		{"new", "", 2, 1, 0, false}, {"paused", setting.MissionPaused, 2, 1, 1, true}, {"exact", setting.MissionPaused, 2, 2, 0, true}, {"unlimited", setting.MissionPaused, -1, 100, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Continuation{Config: setting.AutoPilotSettings{MissionState: tc.state, MaxContinuations: tc.limit}, Used: tc.used}
			if used, resume := c.StartBudget(); used != tc.want || resume != tc.resume {
				t.Fatalf("StartBudget = (%d,%t), want (%d,%t)", used, resume, tc.want, tc.resume)
			}
		})
	}
}
