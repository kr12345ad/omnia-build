package ask

import (
	"strings"
	"testing"

	"github.com/genai-io/san/internal/runtime"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/san/internal/tool"
)

func TestPreparePermissionRemoteComputerSkipsLocalFilePreview(t *testing.T) {
	settings := setting.New(&setting.Data{})
	grants := setting.NewSessionPermissions()
	req := &runtime.PermGateRequest{
		RequestID: "req-remote",
		ToolName:  tool.ToolWrite,
		Input: map[string]any{
			"file_path": "/definitely/not/a/local/file",
			"content":   "hello",
			"computer":  "laptop",
		},
	}
	view, err := PreparePermission(req, t.TempDir(), "default", settings, grants)
	if err != nil {
		t.Fatalf("PreparePermission: %v", err)
	}
	if !strings.Contains(view.Description, "Run Write on laptop") {
		t.Fatalf("remote permission description = %q", view.Description)
	}
	if view.Arguments["computer"] != "laptop" || view.Arguments["file_path"] != "/definitely/not/a/local/file" {
		t.Fatalf("remote permission arguments = %#v", view.Arguments)
	}
	if view.DiffMeta != nil {
		t.Fatalf("remote permission should not compute a local file diff: %#v", view.DiffMeta)
	}
}
