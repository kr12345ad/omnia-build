package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/tool"
)

func TestAgentToolUltraworkCapsAtEightAndReleasesFailedLaunch(t *testing.T) {
	state := tool.NewUltraworkState()
	state.SetActive(true)
	ctx := tool.WithUltrawork(context.Background(), state)
	agentTool := NewAgentTool()
	executor := &recordingExecutor{configOK: true}
	agentTool.SetExecutor(executor)

	for i := 1; i <= tool.UltraworkMaxSubagents; i++ {
		res := agentTool.Execute(ctx, map[string]any{"description": "work", "prompt": "do work"}, ".")
		if !res.Success {
			t.Fatalf("launch %d failed: %s", i, res.Error)
		}
	}
	if got := state.Launched(); got != tool.UltraworkMaxSubagents {
		t.Fatalf("Launched = %d, want %d", got, tool.UltraworkMaxSubagents)
	}
	res := agentTool.Execute(ctx, map[string]any{"description": "extra", "prompt": "too many"}, ".")
	if res.Success || !strings.Contains(res.Error, "at most 8") {
		t.Fatalf("9th launch = %+v, want cap error", res)
	}
	if got := state.Launched(); got != tool.UltraworkMaxSubagents {
		t.Fatalf("rejected 9th launch changed count to %d", got)
	}

	// A launch that fails before creating a worker does not consume a slot.
	state.Reset()
	agentTool.SetExecutor(&recordingExecutor{configOK: true, runErr: context.Canceled})
	failed := agentTool.Execute(ctx, map[string]any{"description": "fail", "prompt": "fail"}, ".")
	if failed.Success || state.Launched() != 0 {
		t.Fatalf("failed launch consumed a slot: result=%+v launched=%d", failed, state.Launched())
	}
}

func TestAgentToolUltraworkContinuationDoesNotConsumeNewLaunch(t *testing.T) {
	state := tool.NewUltraworkState()
	state.SetActive(true)
	ctx := tool.WithUltrawork(context.Background(), state)
	agentTool := NewAgentTool()
	executor := &recordingExecutor{configOK: true}
	agentTool.SetExecutor(executor)

	res := agentTool.Execute(ctx, map[string]any{
		"description":   "continue",
		"prompt":        "follow up",
		"_continuation": continuationApproval{TaskID: "existing-task"},
	}, ".")
	if !res.Success {
		t.Fatalf("continuation failed: %s", res.Error)
	}
	if got := state.Launched(); got != 0 {
		t.Fatalf("continuation consumed a new launch slot: %d", got)
	}
}
