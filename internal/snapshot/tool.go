package snapshot

import (
	"context"
	"strings"

	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
)

// WrapTool decorates a tool with before/after workspace snapshots recorded
// under call.ID. Capture failures never fail the tool call; they simply leave
// that call without a file-rollback snapshot.
func WrapTool(inner sdkagent.Tool, tracker *Tracker) sdkagent.Tool {
	if inner == nil || tracker == nil {
		return inner
	}
	return snapshottedTool{inner: inner, tracker: tracker}
}

type snapshottedTool struct {
	inner   sdkagent.Tool
	tracker *Tracker
}

func (t snapshottedTool) Schema() ai.Schema { return t.inner.Schema() }

func (t snapshottedTool) Run(ctx context.Context, call ai.ToolCall) (sdkagent.Result, error) {
	name := strings.TrimSpace(call.Name)
	if name == "" {
		name = t.inner.Schema().Name
	}
	if !ShouldSnapshotTool(name) {
		return t.inner.Run(ctx, call)
	}
	before, beforeErr := t.tracker.Capture()
	result, err := t.inner.Run(ctx, call)
	if beforeErr == nil && before != "" && call.ID != "" {
		if after, afterErr := t.tracker.Capture(); afterErr == nil && after != "" {
			_ = t.tracker.Record(call.ID, before, after)
		}
	}
	return result, err
}
