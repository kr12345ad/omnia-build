package subagent

import (
	"context"
	"slices"
	"testing"

	"github.com/genai-io/san/internal/tool"
)

func TestWorkerSchemasRespectNestedDepthLimit(t *testing.T) {
	e := &Executor{}
	e.SetParentTools(func() []string { return []string{"Read", "Agent", "AgentStop", "SendMessage"} })
	ceiling := []string{"Read", "Agent", "AgentStop", "SendMessage"}
	config := baseAgentConfig()

	names := func(depth int) []string {
		var out []string
		for _, s := range e.workerSchemas(config, PermissionBypass, ceiling, depth) {
			out = append(out, s.Name)
		}
		slices.Sort(out)
		return out
	}
	atDepth1 := names(1)
	if !slices.Contains(atDepth1, tool.ToolAgent) || !slices.Contains(atDepth1, tool.ToolAgentStop) {
		t.Fatalf("depth 1 tools = %v, want Agent and AgentStop", atDepth1)
	}
	atLimit := names(tool.MaxSubagentDepth)
	if slices.Contains(atLimit, tool.ToolAgent) || slices.Contains(atLimit, tool.ToolAgentStop) {
		t.Fatalf("depth %d tools = %v, must hide Agent and AgentStop", tool.MaxSubagentDepth, atLimit)
	}
	if !slices.Contains(atLimit, tool.ToolSendMessage) {
		t.Fatalf("depth limit removed SendMessage: %v", atLimit)
	}
}

func TestChildPermissionDeniesDelegationAtDepthLimit(t *testing.T) {
	p := childPermission{
		config: baseAgentConfig(),
		mode:   PermissionBypass,
		depth:  tool.MaxSubagentDepth,
	}
	for _, name := range []string{tool.ToolAgent, tool.ToolAgentStop} {
		res := p.Resolve(context.Background(), name, map[string]any{}, false, "")
		if res.Decision != "deny" {
			t.Fatalf("depth-limit %s decision = %+v, want deny", name, res)
		}
	}
	// Below the limit the bypass policy allows delegation, while Cron stays main-only.
	p.depth = 1
	if res := p.Resolve(context.Background(), tool.ToolAgent, map[string]any{}, false, ""); res.Decision != "allow" {
		t.Fatalf("depth-1 Agent decision = %+v, want allow", res)
	}
	if res := p.Resolve(context.Background(), tool.ToolCron, map[string]any{}, false, ""); res.Decision != "deny" {
		t.Fatalf("Cron decision = %+v, want deny", res)
	}
}
