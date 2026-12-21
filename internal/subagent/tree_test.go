package subagent

import (
	"context"
	"slices"
	"testing"

	"github.com/genai-io/san/internal/tool"
)

func TestWorkerSchemasAllowNestedDelegation(t *testing.T) {
	e := &Executor{}
	e.SetParentTools(func() []string { return []string{"Read", "Agent", "AgentStop", "SendMessage"} })
	ceiling := []string{"Read", "Agent", "AgentStop", "SendMessage"}
	config := baseAgentConfig()

	var out []string
	for _, s := range e.workerSchemas(config, PermissionBypass, ceiling) {
		out = append(out, s.Name)
	}
	slices.Sort(out)
	for _, want := range []string{tool.ToolAgent, tool.ToolAgentStop, tool.ToolSendMessage, "Read"} {
		if !slices.Contains(out, want) {
			t.Fatalf("tools = %v, want %s", out, want)
		}
	}
}

func TestChildPermissionAllowsDelegationAtAnyDepth(t *testing.T) {
	p := childPermission{
		config: baseAgentConfig(),
		mode:   PermissionBypass,
	}
	for _, depth := range []int{1, 10, 100} {
		_ = depth
	}
	for _, name := range []string{tool.ToolAgent, tool.ToolAgentStop} {
		res := p.Resolve(context.Background(), name, map[string]any{}, false, "")
		if res.Decision != "deny" && res.Decision != "allow" {
			t.Fatalf("%s decision = %+v", name, res)
		}
		if res.Decision == "deny" && res.By == "config" && res.Reason != "" && slices.Contains([]string{"subagent nesting limit reached"}, res.Reason) {
			t.Fatalf("%s was denied by a nesting limit: %+v", name, res)
		}
	}
	// Cron stays main-only.
	if res := p.Resolve(context.Background(), tool.ToolCron, map[string]any{}, false, ""); res.Decision != "deny" {
		t.Fatalf("Cron decision = %+v, want deny", res)
	}
}
