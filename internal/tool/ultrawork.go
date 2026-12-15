package tool

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/genai-io/san/internal/core"
	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
)

const (
	// UltraworkMinSubagents is the minimum number of new subagents every
	// ultrawork task must launch.
	UltraworkMinSubagents = 4
	// UltraworkMaxSubagents caps new subagents per user task.
	UltraworkMaxSubagents = 8
	// UltraworkMaxNudges bounds corrective continuations when a model tries to
	// finish a task without launching the required fan-out.
	UltraworkMaxNudges = 2
)

// UltraworkState tracks the per-task subagent fan-out for Ultrawork mode.
// The host resets it for each new user task; the main runtime's tool gate and
// Agent tool share it across goroutines.
type UltraworkState struct {
	mu       sync.Mutex
	active   bool
	launched int
}

// NewUltraworkState returns a disabled ultrawork state. Hosts enable it when
// the session enters ModeUltrawork.
func NewUltraworkState() *UltraworkState { return &UltraworkState{} }

// SetActive toggles enforcement. Entering or leaving the mode starts a fresh
// task window so a prior task's count cannot leak into the next one.
func (s *UltraworkState) SetActive(active bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != active {
		s.active = active
		s.launched = 0
	}
}

// Active reports whether ultrawork enforcement is enabled.
func (s *UltraworkState) Active() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

// Reset starts a fresh subagent budget for the next user task.
func (s *UltraworkState) Reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.launched = 0
	s.mu.Unlock()
}

// Launched reports how many new subagent launches have been reserved for the
// current task.
func (s *UltraworkState) Launched() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.launched
}

// ReserveLaunch claims one slot in the current task's 4–8 subagent budget.
// managed is false when ultrawork is inactive (nothing to release). ok is
// false when the max of 8 has already been reached.
func (s *UltraworkState) ReserveLaunch() (managed, ok bool) {
	if s == nil {
		return false, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return false, true
	}
	if s.launched >= UltraworkMaxSubagents {
		return true, false
	}
	s.launched++
	return true, true
}

// ReleaseLaunch returns a reserved slot when a launch failed before a worker
// existed.
func (s *UltraworkState) ReleaseLaunch() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.launched > 0 {
		s.launched--
	}
	s.mu.Unlock()
}

// UltraworkFromContext returns the ultrawork state bound to a main-runtime
// tool call, or nil for ordinary and subagent calls.
func UltraworkFromContext(ctx context.Context) *UltraworkState {
	state, _ := ctx.Value(ultraworkKey{}).(*UltraworkState)
	return state
}

type ultraworkKey struct{}

// WithUltrawork binds ultrawork enforcement to main-runtime tool calls.
func WithUltrawork(ctx context.Context, state *UltraworkState) context.Context {
	if state == nil {
		return ctx
	}
	return context.WithValue(ctx, ultraworkKey{}, state)
}

// Gate enforces the ultrawork orchestration contract on the main agent:
// non-Agent tools are rejected until 4 subagents have launched, and Agent
// launches beyond 8 are rejected.
func (s *UltraworkState) Gate() core.Gate {
	if s == nil {
		return nil
	}
	return func(_ context.Context, call sdkagent.PreToolContext) (sdkagent.Decision, error) {
		if !s.Active() {
			return sdkagent.Decision{}, nil
		}
		named := call.Call.Name
		if named == ToolAgent {
			if s.Launched() >= UltraworkMaxSubagents {
				return sdkagent.Decision{
					Block:  true,
					Reason: fmt.Sprintf("ultrawork mode: maximum %d new subagents per task reached; use SendMessage to follow up with an existing subagent or finish the task.", UltraworkMaxSubagents),
				}, nil
			}
			return sdkagent.Decision{}, nil
		}
		if launched := s.Launched(); launched < UltraworkMinSubagents {
			return sdkagent.Decision{
				Block: true,
				Reason: fmt.Sprintf("ultrawork mode: launch %d-%d new subagents with the Agent tool before using %s (%d/%d launched). Call Agent multiple times in one response, each with a distinct task brief.",
					UltraworkMinSubagents, UltraworkMaxSubagents, named, launched, UltraworkMinSubagents),
			}, nil
		}
		return sdkagent.Decision{}, nil
	}
}

// UltraworkDirective is the harness reminder attached to every user task while
// ultrawork mode is active.
func UltraworkDirective() string {
	return strings.TrimSpace(`ULTRAWORK MODE ACTIVE

This mode forces parallel subagent execution for every user task, regardless of task size. The harness enforces these rules:

1. Before using any other tool, launch 4 to 8 new subagents with the Agent tool in one response. Use 4 for small or simple tasks; scale up to 8 only when the task has more independent parts.
2. Give each subagent a distinct, self-contained brief: goal, relevant paths and findings, constraints, and validation plan. Do not duplicate delegated work.
3. Launch the Agent calls concurrently (multiple Agent tool calls in the same response). Use background execution only when you can do useful work while they run.
4. Once at least 4 subagents have been launched, you may use other tools to coordinate, inspect, or verify. Never launch more than 8 new subagents for one user task. SendMessage to an existing subagent does not count as a new launch.
5. You remain responsible for the final result: integrate their findings, verify important claims, and report what was done.

Non-Agent tools are rejected until 4 subagents have launched, Agent calls beyond 8 are rejected, and an early finish is continued until the fan-out requirement is satisfied.`)
}

// UltraworkNudge is the corrective message sent when a turn stops before the
// minimum 4 subagents have launched.
func UltraworkNudge(launched int) string {
	remaining := max(UltraworkMinSubagents-launched, 0)
	if remaining == 0 {
		return "ULTRAWORK MODE: launch requirements are satisfied; continue and finish the task."
	}
	return fmt.Sprintf("ULTRAWORK MODE GATE: only %d of the required %d minimum subagents have been launched for this task. Do not finish yet. Immediately call the Agent tool to launch %d more subagent(s) in parallel (minimum %d, maximum %d total for this task), each with a distinct self-contained brief. After their results arrive, integrate and verify them before answering.",
		launched, UltraworkMinSubagents, remaining, UltraworkMinSubagents, UltraworkMaxSubagents)
}
