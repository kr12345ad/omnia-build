package fs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/genai-io/san/internal/tool/toolresult"
)

func TestShellBatchValidation(t *testing.T) {
	many := make([]any, 21)
	for i := range many {
		many[i] = fmt.Sprintf("echo %d", i)
	}
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"empty array", map[string]any{"commands": []any{}}, "non-empty"},
		{"too many", map[string]any{"commands": many}, "at most 20"},
		{"non-string", map[string]any{"commands": []any{1}}, "must be a string"},
		{"empty item", map[string]any{"commands": []any{"echo ok", " "}}, "must not be empty"},
		{"both forms", map[string]any{"command": "echo", "commands": []any{"echo"}}, "either command or commands"},
		{"background", map[string]any{"commands": []any{"echo"}, "execution_mode": shellBackgroundJob}, "foreground"},
	}
	worker := bashTool(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := worker.ExecuteApproved(context.Background(), tc.params, t.TempDir())
			if res.Success || !strings.Contains(res.Error, tc.want) {
				t.Fatalf("result=%+v, want error containing %q", res, tc.want)
			}
			if _, err := worker.PreparePermission(context.Background(), tc.params, t.TempDir()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PreparePermission error=%v, want %q", err, tc.want)
			}
		})
	}
}

func TestShellBatchRunsTwentyConcurrently(t *testing.T) {
	commands := make([]any, 20)
	for i := 0; i < 20; i++ {
		commands[i] = fmt.Sprintf("sleep 0.25; printf 'item-%02d\\n'", i)
	}
	start := time.Now()
	res := bashTool(t).ExecuteApproved(context.Background(), map[string]any{
		"commands":   commands,
		"timeout_ms": 15000,
	}, t.TempDir())
	elapsed := time.Since(start)
	if !res.Success {
		t.Fatalf("batch failed: %s\n%s", res.Error, res.Output)
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("20 commands took %s; expected concurrent execution well under serial 5s", elapsed)
	}
	if !strings.Contains(res.Output, "Batch: 20 command(s) · 20 ok · 0 failed") {
		t.Fatalf("batch summary missing:\n%s", res.Output)
	}
	for i := 0; i < 20; i++ {
		if want := fmt.Sprintf("item-%02d", i); !strings.Contains(res.Output, want) {
			t.Fatalf("batch output missing %s:\n%s", want, res.Output)
		}
	}
	batch, ok := res.HookResponse.(map[string]any)["batch"].([]any)
	if !ok || len(batch) != 20 {
		t.Fatalf("hook batch metadata = %#v, want 20 entries", res.HookResponse)
	}
}

func TestShellBatchReportsPartialFailure(t *testing.T) {
	res := bashTool(t).ExecuteApproved(context.Background(), map[string]any{
		"commands": []any{"printf 'ok\\n'", "false"},
	}, t.TempDir())
	if res.Success || !strings.Contains(res.Error, "1 of 2 commands failed") {
		t.Fatalf("result=%+v, want partial failure", res)
	}
	if !strings.Contains(res.Output, "1 ok") || !strings.Contains(res.Output, "1 failed") || !strings.Contains(res.Output, "exit code 1") {
		t.Fatalf("output missing per-command failure:\n%s", res.Output)
	}
	details, ok := res.Details.(toolresult.BashDetails)
	if !ok || details.Error != "1 of 2 commands failed" {
		t.Fatalf("details = %#v", res.Details)
	}
}

func TestShellBatchPermissionMetadata(t *testing.T) {
	req, err := bashTool(t).PreparePermission(context.Background(), map[string]any{
		"commands": []any{"true", "false"},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if req.BashMeta == nil || req.BashMeta.Command != "true\nfalse" || req.BashMeta.RunBackground {
		t.Fatalf("permission metadata = %#v", req.BashMeta)
	}
}
