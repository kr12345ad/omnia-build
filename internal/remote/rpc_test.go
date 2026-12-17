package remote

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/genai-io/san/internal/tool/register"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestDefaultToolExecutorWriteReadAndDenylist(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	res, err := DefaultToolExecutor(ctx, "Write", map[string]any{
		"file_path": "note.txt",
		"content":   "hello remote\n",
	}, dir)
	if err != nil {
		t.Fatalf("Write executor error: %v", err)
	}
	if !res.Success {
		t.Fatalf("Write failed: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dir, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello remote\n" {
		t.Fatalf("written content = %q", data)
	}

	res, err = DefaultToolExecutor(ctx, "read", map[string]any{"file_path": "note.txt"}, dir)
	if err != nil {
		t.Fatalf("Read executor error: %v", err)
	}
	if !res.Success {
		t.Fatalf("Read failed: %+v", res)
	}
	text := res.FormatForLLM()
	if !strings.Contains(text, "hello remote") {
		t.Fatalf("Read output missing content: %q (lines=%+v output=%q)", text, res.Lines, res.Output)
	}

	for _, excluded := range []string{"AskUserQuestion", "Agent", "AgentStop", "SendMessage", "Skill", "Cron"} {
		if _, err := DefaultToolExecutor(ctx, excluded, map[string]any{}, dir); err == nil {
			t.Errorf("DefaultToolExecutor(%s) succeeded; want rejection", excluded)
		}
	}
	if _, err := DefaultToolExecutor(ctx, "NoSuchTool", nil, dir); err == nil {
		t.Fatal("DefaultToolExecutor(unknown) succeeded")
	}
	if res, err := DefaultToolExecutor(ctx, "Read", nil, dir); err != nil || res.Success {
		t.Fatalf("DefaultToolExecutor(Read without required params) = (%+v, %v), want failed result and nil error", res, err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DefaultToolExecutor(canceled, "Read", map[string]any{"file_path": "note.txt"}, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled executor error = %v, want context.Canceled", err)
	}
}

func TestWireToolResultRoundTrip(t *testing.T) {
	original := toolresult.ToolResult{
		Success: true,
		Output:  "output text",
		Error:   "",
		Metadata: toolresult.ResultMetadata{
			Title: "Read", Icon: "i", Subtitle: "sub", Size: 123,
			Duration: 2500 * time.Millisecond, LineCount: 4, ItemCount: 2,
			StatusCode: 200, Truncated: true,
		},
		Lines: []toolresult.ContentLine{
			{LineNo: 5, Text: "code", Type: toolresult.LineMatch, File: "a.go"},
			{LineNo: 0, Text: "header", Type: toolresult.LineHeader},
		},
		Images: []ai.Image{{MediaType: "image/png", Data: "aGVsbG8=", FileName: "pic.png"}},
		Details: map[string]any{
			"files": []any{"a.go", "b.go"},
			"count": float64(2),
		},
	}
	wire := toWireToolResult(original)
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	var decodedWire wireToolResult
	if err := json.Unmarshal(raw, &decodedWire); err != nil {
		t.Fatal(err)
	}
	got := fromWireToolResult(decodedWire)
	if got.Success != original.Success || got.Output != original.Output || got.Error != original.Error {
		t.Fatalf("basic fields mismatch: %+v", got)
	}
	if got.Metadata != original.Metadata {
		t.Fatalf("metadata mismatch: %+v vs %+v", got.Metadata, original.Metadata)
	}
	if len(got.Lines) != 2 || got.Lines[0] != original.Lines[0] || got.Lines[1] != original.Lines[1] {
		t.Fatalf("lines mismatch: %+v", got.Lines)
	}
	if len(got.Images) != 1 || got.Images[0] != original.Images[0] {
		t.Fatalf("images mismatch: %+v", got.Images)
	}
	details, ok := got.Details.(json.RawMessage)
	if !ok {
		t.Fatalf("Details type = %T, want json.RawMessage", got.Details)
	}
	var decodedDetails map[string]any
	if err := json.Unmarshal(details, &decodedDetails); err != nil {
		t.Fatal(err)
	}
	if decodedDetails["count"] != float64(2) {
		t.Fatalf("details mismatch: %s", details)
	}

	// Non-JSON-serializable Details is omitted.
	bad := toWireToolResult(toolresult.ToolResult{Success: true, Details: func() {}})
	if bad.Details != nil {
		t.Fatalf("non-serializable Details = %s, want nil", bad.Details)
	}
	if got := fromWireToolResult(bad); got.Details != nil {
		t.Fatalf("round-tripped non-serializable Details = %#v, want nil", got.Details)
	}

	// Non-JSON-serializable output HookResponse/SkillInfo are ignored.
	hook := toWireToolResult(toolresult.ToolResult{
		Success:      true,
		Output:       "ok",
		HookResponse: func() {},
		SkillInfo:    &toolresult.SkillResultInfo{SkillName: "x"},
	})
	if got := fromWireToolResult(hook); got.SkillInfo != nil || got.HookResponse != nil {
		t.Fatalf("ignored fields leaked: %+v", got)
	}
}
