package runtime

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/perm"
	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/aitest"
)

func TestUltraworkGateWiringBlocksEarlyToolsAndCapsLaunches(t *testing.T) {
	state := tool.NewUltraworkState()
	state.SetActive(true)
	var agentRuns, probeRuns atomic.Int32

	agentTool := sdkagent.ToolFunc("Agent", "test subagent launcher", func(context.Context, struct{}) (sdkagent.Result, error) {
		agentRuns.Add(1)
		if managed, ok := state.ReserveLaunch(); !managed || !ok {
			return sdkagent.TextResult("cap"), nil
		}
		return sdkagent.TextResult("launched"), nil
	})
	probeTool := sdkagent.ToolFunc("Probe", "test probe", func(context.Context, struct{}) (sdkagent.Result, error) {
		probeRuns.Add(1)
		return sdkagent.TextResult("probed"), nil
	})

	calls := func(prefix string, n int) ai.Response {
		var content ai.Content
		for i := range n {
			content = append(content, ai.ToolCallBlock(ai.ToolCall{
				ID:    prefix + string(rune('a'+i)),
				Name:  "Agent",
				Input: `{}`,
			}))
		}
		return ai.Response{Content: content, StopReason: ai.StopToolUse}
	}
	probeCall := func(id string) ai.Response {
		return ai.Response{
			Content:    ai.Content{ai.ToolCallBlock(ai.ToolCall{ID: id, Name: "Probe", Input: `{}`})},
			StopReason: ai.StopToolUse,
		}
	}
	driver := aitest.New(
		aitest.Replies(probeCall("probe-blocked")),
		aitest.Replies(calls("a", 4)),
		aitest.Replies(probeCall("probe-ok")),
		aitest.Replies(calls("b", 4)),
		aitest.Replies(calls("c", 1)),
		aitest.Says("done"),
	)

	results := map[string]string{}
	params := BuildParams{
		Provider:    headlessProvider{driver},
		ModelID:     "fake",
		CWD:         t.TempDir(),
		Ultrawork:   state,
		NativeTools: []core.Tool{agentTool, probeTool},
		PermissionRules: func(string, map[string]any) PermDecisionResult {
			return PermDecisionResult{Decision: perm.Permit, By: "test"}
		},
		OnEvent: func(ev core.Event) {
			if e, ok := ev.(sdkagent.ToolEnd); ok {
				text := sdkagent.ResultContent(e.Result, e.Err).Text()
				if e.Err != nil {
					text += " " + e.Err.Error()
				}
				results[e.ID] = text
			}
		},
	}
	res, err := RunHeadless(context.Background(), params, core.UserMessage("do work", nil), nil)
	if err != nil {
		t.Fatalf("RunHeadless: %v", err)
	}
	if res == nil || !strings.Contains(res.Content, "done") {
		t.Fatalf("result = %+v, want done", res)
	}
	if got := agentRuns.Load(); got != tool.UltraworkMaxSubagents {
		t.Fatalf("Agent tool ran %d times, want %d", got, tool.UltraworkMaxSubagents)
	}
	if got := probeRuns.Load(); got != 1 {
		t.Fatalf("Probe tool ran %d times, want once (after fan-out)", got)
	}
	if got := state.Launched(); got != tool.UltraworkMaxSubagents {
		t.Fatalf("state.Launched = %d, want %d", got, tool.UltraworkMaxSubagents)
	}
	if text := results["probe-blocked"]; !strings.Contains(strings.ToLower(text), "ultrawork") && !strings.Contains(text, "Agent tool") {
		t.Fatalf("early Probe result = %q, want ultrawork block", text)
	}
	if text := results["ca"]; !strings.Contains(strings.ToLower(text), "maximum 8") {
		t.Fatalf("9th Agent result = %q, want max-8 block", text)
	}
}
