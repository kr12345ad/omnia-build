package subagent

import (
	"context"
	"testing"

	"github.com/genai-io/san/internal/task"
	"github.com/genai-io/san/internal/tool"
	agenttools "github.com/genai-io/san/internal/tool/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/aitest"
)

func TestNestedSubagentRunsThroughAgentToolAndBuildsTaskTree(t *testing.T) {
	ctx := context.Background()
	store, parent := continuationSessions(t, "nested-owner")
	cwd := t.TempDir()

	driver := aitest.New(
		aitest.Asks(ai.ToolCall{ID: "spawn-grandchild", Name: tool.ToolAgent, Input: `{"description":"grandchild work","prompt":"do the grandchild work"}`}),
		aitest.Says("grandchild answer"),
		aitest.Says("child answer"),
	)
	executor := NewExecutor(continuationProvider{driver}, cwd, "aitest", nil)
	pool := task.NewRunSet()
	executor.ConfigureOwner(pool, Default(), nil, nil)
	executor.SetParentTools(func() []string { return []string{tool.ToolAgent, tool.ToolAgentStop, tool.ToolSendMessage} })
	executor.SetParentPermissionMode(func() PermissionMode { return PermissionBypass })
	if err := executor.SetSessions(store, parent); err != nil {
		t.Fatal(err)
	}

	original, _ := tool.Get(tool.ToolAgent)
	agentTool := agenttools.NewAgentTool()
	agentTool.SetExecutor(NewExecutorAdapter(executor))
	tool.Register(agentTool)
	t.Cleanup(func() {
		if original != nil {
			tool.Register(original)
		}
	})

	result, err := executor.Run(ctx, tool.AgentExecRequest{
		Prompt:              "do the child work",
		Description:         "do the child work",
		ParentToolCallID:    "launch-child",
		ResolvedAgentConfig: &AgentConfig{Name: "worker", PermissionMode: PermissionBypass},
	})
	if err != nil {
		t.Fatalf("nested run failed: %v", err)
	}
	if result.Content != "child answer" {
		t.Fatalf("child result = %q, want child answer", result.Content)
	}
	if result.StepCount < 2 {
		t.Fatalf("child steps = %d, want at least 2", result.StepCount)
	}

	var rootTask, nestedTask *task.AgentTask
	for _, bg := range pool.List() {
		info := bg.GetStatus()
		if info.Type != task.TaskTypeAgent {
			continue
		}
		agentTask, ok := bg.(*task.AgentTask)
		if !ok {
			continue
		}
		switch {
		case info.Description == "do the child work":
			rootTask = agentTask
		case info.Description == "grandchild work":
			nestedTask = agentTask
		}
	}
	if rootTask == nil || nestedTask == nil {
		t.Fatalf("expected child and grandchild tasks, got %+v", pool.List())
	}
	rootInfo, nestedInfo := rootTask.GetStatus(), nestedTask.GetStatus()
	if rootInfo.ParentAgentTaskID != "" {
		t.Fatalf("root task parent = %q, want empty", rootInfo.ParentAgentTaskID)
	}
	if nestedInfo.ParentAgentTaskID != rootTask.GetID() {
		t.Fatalf("nested task parent = %q, want %q", nestedInfo.ParentAgentTaskID, rootTask.GetID())
	}
	if nestedInfo.ParentSessionID != parent.ID() {
		t.Fatalf("nested task session = %q, want %q", nestedInfo.ParentSessionID, parent.ID())
	}
}
