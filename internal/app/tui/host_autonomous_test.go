package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/runtime"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
)

func autonomousTestHost() *Host {
	h := &Host{mode: setting.ModeAutoPilot}
	h.autoPilot = setting.AutoPilotSettings{Autonomous: true, MissionState: setting.MissionRunning, Mission: "ship it"}
	h.autoPilot.EngageAutonomous()
	h.autoPilot.Mission = "ship it"
	h.autoPilot.MissionState = setting.MissionRunning
	h.autopilotSnap.Store(&autopilotSnapshot{cfg: h.autoPilot.Clone()})
	return h
}

func TestAutonomousQuestionAnswersHeuristic(t *testing.T) {
	tests := []struct {
		name string
		req  *tool.QuestionRequest
		want map[int][]string
	}{
		{
			name: "recommended wins over first",
			req: &tool.QuestionRequest{Questions: []tool.Question{
				{Question: "Where?", Options: []tool.QuestionOption{{Label: "New file"}, {Label: "Existing module", Description: "Recommended: matches current layout"}}},
			}},
			want: map[int][]string{0: {"Existing module"}},
		},
		{
			name: "falls back to first option",
			req: &tool.QuestionRequest{Questions: []tool.Question{
				{Question: "Color?", Options: []tool.QuestionOption{{Label: "Blue"}, {Label: "Red"}}},
			}},
			want: map[int][]string{0: {"Blue"}},
		},
		{
			name: "multi-select keeps every recommendation",
			req: &tool.QuestionRequest{Questions: []tool.Question{
				{Question: "Include?", MultiSelect: true, Options: []tool.QuestionOption{
					{Label: "Tests", Description: "recommended"},
					{Label: "Docs"},
					{Label: "Benchmarks", Description: "default choice"},
				}},
			}},
			want: map[int][]string{0: {"Tests", "Benchmarks"}},
		},
		{name: "no questions", req: &tool.QuestionRequest{}, want: nil},
		{name: "no options anywhere", req: &tool.QuestionRequest{Questions: []tool.Question{{Question: "?"}}}, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := autonomousQuestionAnswers(tc.req)
			if len(got) != len(tc.want) {
				t.Fatalf("answers = %v, want %v", got, tc.want)
			}
			for i, want := range tc.want {
				if strings.Join(got[i], ",") != strings.Join(want, ",") {
					t.Errorf("answers[%d] = %v, want %v", i, got[i], want)
				}
			}
		})
	}
}

func TestAutonomousApprovalNeverPrompts(t *testing.T) {
	h := autonomousTestHost()
	if !h.autonomousActive() {
		t.Fatal("test host should be autonomous-active")
	}
	req := &runtime.PermGateRequest{
		Context:  context.Background(),
		ToolName: "Bash",
		Input:    map[string]any{"command": "rm -rf /tmp/x"},
		Response: make(chan runtime.PermGateResponse, 1),
	}
	h.showApprovalNow(req)
	select {
	case resp := <-req.Response:
		if resp.Allow || resp.By != "autopilot" || !strings.Contains(resp.Reason, "no human") {
			t.Fatalf("response = %+v, want an immediate autonomous denial", resp)
		}
	default:
		t.Fatal("showApprovalNow blocked instead of answering immediately")
	}
}

func TestAutonomousWorkerApprovalDeniedWithoutPrompt(t *testing.T) {
	h := autonomousTestHost()
	allow, reason := h.requestWorkerApproval(context.Background(), "task-1", &perm.PermissionRequest{ToolName: "Bash"})
	if allow || !strings.Contains(reason, "no human") {
		t.Fatalf("worker approval = %v, %q; want immediate autonomous denial", allow, reason)
	}
}

func TestNonAutonomousApprovalStillPrompts(t *testing.T) {
	h := &Host{mode: setting.ModeAutoPilot}
	h.autoPilot = setting.AutoPilotSettings{MissionState: setting.MissionRunning}
	h.autopilotSnap.Store(&autopilotSnapshot{cfg: h.autoPilot.Clone()})
	if h.autonomousActive() {
		t.Fatal("plain autopilot must not read as autonomous")
	}
	// requestWorkerApproval would block on a human prompt here, so assert
	// the autonomous fallback stays closed via the question path instead.
	if resp, ok := h.tryAutonomousAnswerQuestion(context.Background(), &tool.QuestionRequest{
		Questions: []tool.Question{{Question: "?", Options: []tool.QuestionOption{{Label: "Yes"}}}},
	}); ok || resp != nil {
		t.Fatalf("non-autonomous question fallback = %v, %v; want none", resp, ok)
	}
}
