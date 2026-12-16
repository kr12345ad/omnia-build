package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/hook"
	"github.com/genai-io/san/internal/session"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/snapshot"
	"github.com/genai-io/san/tests/integration/testutil"
	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/aitest"
)

func TestRuntimeToolChangesAreSnapshottedForUndo(t *testing.T) {
	workspace := t.TempDir()
	existing := filepath.Join(workspace, "existing.txt")
	if err := os.WriteFile(existing, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := testutil.OpenSessionStore(t, t.TempDir())
	rec, err := store.Create(context.Background(), session.CreateOptions{
		AgentID:    "main",
		InitialCWD: workspace,
		Config:     &session.EventConfig{Model: new("fake")},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rec.Close() })

	const toolName = "mcp__fixture__mutate"
	data := setting.NewData()
	data.Permissions.Allow = []string{toolName}
	hooks := hook.NewEngine(data, rec.ID(), t.TempDir(), rec.Path())
	hooks.SetCompletionRecorder(session.NewRecorder(rec, "fake").RecordHook)
	fixture := sdkagent.ToolFunc(toolName, "mutate workspace", func(context.Context, struct{}) (sdkagent.Result, error) {
		if err := os.WriteFile(existing, []byte("after\n"), 0o644); err != nil {
			return sdkagent.Result{}, err
		}
		if err := os.WriteFile(filepath.Join(workspace, "created.txt"), []byte("new\n"), 0o644); err != nil {
			return sdkagent.Result{}, err
		}
		return sdkagent.TextResult("mutated"), nil
	})
	driver := aitest.New(
		aitest.Replies(ai.Response{Content: ai.Content{ai.ToolCallBlock(ai.ToolCall{ID: "call-mutate", Name: toolName, Input: `{}`})}, StopReason: ai.StopToolUse}),
		aitest.Says("done"),
	)
	policy := PermissionPolicy{Settings: data, Session: setting.NewSessionPermissions()}
	params := BuildParams{
		Provider:         headlessProvider{driver},
		ModelID:          "fake",
		CWD:              workspace,
		MCPTools:         []core.Tool{fixture},
		SessionID:        rec.ID(),
		Recording:        rec,
		HookEngine:       hooks,
		PermissionRules:  policy.Decide,
		CanApproveByHook: policy.CanApproveByHook,
	}
	rt := &Runtime{}
	if err := rt.Start(params, nil); err != nil {
		t.Fatal(err)
	}
	defer stopRuntime(t, rt)
	if err := rt.Send(core.UserMessage("change files", nil)); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-rt.Outbox():
			if _, ok := ev.(core.TurnEnded); !ok {
				continue
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn end")
		}
		break
	}

	proj := rec.Snapshot()
	callIDs := session.ToolCallIDs(proj.Events())
	if len(callIDs) == 0 {
		t.Fatalf("session has no tool calls: %+v", proj.Events())
	}
	tracker := snapshot.TrackerForSession(rec.Path(), workspace)
	if tracker == nil {
		t.Fatal("snapshot tracker not available")
	}
	result, err := tracker.Rollback(callIDs)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Restored) != 2 {
		t.Fatalf("restored = %v, want existing.txt and created.txt", result.Restored)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "before\n" {
		t.Fatalf("existing.txt = %q, %v; want before", got, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("created.txt should be removed, stat err=%v", err)
	}
}
