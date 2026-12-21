package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/tool"
)

func TestAgentToolNestedLineageAndDepthLimit(t *testing.T) {
	executor := &recordingExecutor{configOK: true}
	agentTool := NewAgentTool()
	agentTool.SetExecutor(executor)

	ctx := tool.WithAgentLineage(context.Background(), tool.AgentLineage{TaskID: "parent-task", Depth: 1})
	result := agentTool.Execute(ctx, map[string]any{"description": "nested", "prompt": "do nested work"}, ".")
	if !result.Success {
		t.Fatalf("nested Execute failed: %s", result.Error)
	}
	if executor.runReq.Depth != 2 || executor.runReq.ParentAgentTaskID != "parent-task" {
		t.Fatalf("nested request = depth %d parent %q; want 2 / parent-task", executor.runReq.Depth, executor.runReq.ParentAgentTaskID)
	}

	deep := tool.WithAgentLineage(context.Background(), tool.AgentLineage{TaskID: "deep", Depth: 100})
	if res := agentTool.Execute(deep, map[string]any{"description": "nested deep", "prompt": "keep going"}, "."); !res.Success {
		t.Fatalf("deep Execute = %+v", res)
	}
	if executor.runReq.Depth != 101 {
		t.Fatalf("deep request depth = %d, want 101", executor.runReq.Depth)
	}
}
