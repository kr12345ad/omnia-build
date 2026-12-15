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

	over := tool.WithAgentLineage(context.Background(), tool.AgentLineage{TaskID: "deep", Depth: tool.MaxSubagentDepth})
	if res := agentTool.Execute(over, map[string]any{"description": "too deep", "prompt": "nope"}, "."); res.Success || !strings.Contains(res.Error, "nesting limit") {
		t.Fatalf("depth limit Execute = %+v", res)
	}
	if _, err := agentTool.PreparePermission(over, map[string]any{"prompt": "nope"}, "."); err == nil || !strings.Contains(err.Error(), "nesting limit") {
		t.Fatalf("depth limit PreparePermission = %v", err)
	}
}
