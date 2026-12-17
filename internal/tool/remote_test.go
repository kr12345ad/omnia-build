package tool

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/genai-io/sdk-go/pkg/ai"
)

type fakeRemoteRouter struct {
	computers []RemoteComputer
	calls     []fakeRemoteCall
	err       error
	result    toolresult.ToolResult
}

type fakeRemoteCall struct {
	computer string
	tool     string
	params   map[string]any
}

func (r *fakeRemoteRouter) RemoteComputers() []RemoteComputer { return r.computers }
func (r *fakeRemoteRouter) RemoteCall(_ context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	copied := make(map[string]any, len(params))
	for k, v := range params {
		copied[k] = v
	}
	r.calls = append(r.calls, fakeRemoteCall{computer: computer, tool: toolName, params: copied})
	if r.err != nil {
		return toolresult.ToolResult{}, r.err
	}
	return r.result, nil
}

type fakeLocalTool struct {
	name  string
	calls int
}

func (f *fakeLocalTool) Name() string        { return f.name }
func (f *fakeLocalTool) Description() string { return "fake" }
func (f *fakeLocalTool) Icon() string        { return "*" }
func (f *fakeLocalTool) Schema() core.ToolSchema {
	return core.ToolSchema{Name: f.name, Definition: map[string]any{"type": "object", "properties": map[string]any{}}}
}
func (f *fakeLocalTool) Execute(_ context.Context, _ map[string]any, _ string) toolresult.ToolResult {
	f.calls++
	return toolresult.ToolResult{Success: true, Output: "local-ok"}
}

func schemaProps(t *testing.T, schemas []core.ToolSchema, name string) map[string]any {
	t.Helper()
	for _, schema := range schemas {
		if schema.Name != name {
			continue
		}
		def, ok := schema.Definition.(map[string]any)
		if !ok {
			t.Fatalf("%s definition is not a map: %#v", name, schema.Definition)
		}
		props, ok := def["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s properties is not a map: %#v", name, def["properties"])
		}
		return props
	}
	t.Fatalf("schema %q not found", name)
	return nil
}

func TestRemoteComputerParameterOnlyAppearsWhenPaired(t *testing.T) {
	previous := GetRemoteRouter()
	t.Cleanup(func() { SetRemoteRouter(previous) })
	SetRemoteRouter(nil)

	for _, schema := range GetToolSchemasWith(SchemaOptions{}) {
		if !IsRemoteCapableTool(schema.Name) {
			continue
		}
		props := schemaProps(t, GetToolSchemasWith(SchemaOptions{}), schema.Name)
		if _, exists := props["computer"]; exists {
			t.Fatalf("%s schema exposes computer with no paired computers", schema.Name)
		}
	}

	router := &fakeRemoteRouter{computers: []RemoteComputer{
		{ID: "remote-1", Name: "laptop", Platform: "linux", CWD: "/home/laptop"},
	}}
	SetRemoteRouter(router)
	schemas := GetToolSchemasWith(SchemaOptions{MCPTools: func() []core.ToolSchema {
		return []core.ToolSchema{{Name: "mcp__demo__tool", Definition: map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}}}}
	}})
	for _, name := range []string{ToolRead, ToolBash, ToolEdit, ToolWrite, ToolPatch} {
		props := schemaProps(t, schemas, name)
		prop, ok := props["computer"].(map[string]any)
		if !ok {
			t.Fatalf("%s schema missing computer property: %#v", name, props)
		}
		enum, ok := prop["enum"].([]string)
		if !ok || len(enum) != 1 || enum[0] != "laptop" {
			t.Fatalf("%s computer enum = %#v", name, prop["enum"])
		}
		if desc, _ := prop["description"].(string); !strings.Contains(desc, "laptop") {
			t.Fatalf("%s computer description = %q", name, desc)
		}
	}
	for _, name := range []string{ToolAskUserQuestion, ToolCron, ToolSkill, "mcp__demo__tool"} {
		props := schemaProps(t, schemas, name)
		if _, exists := props["computer"]; exists {
			t.Fatalf("%s should not expose a computer parameter", name)
		}
	}

	// A second computer makes the enum list both names; duplicate names drop
	// the enum but keep the free-form computer field.
	router.computers = append(router.computers, RemoteComputer{ID: "remote-2", Name: "desktop", Platform: "darwin"})
	props := schemaProps(t, GetToolSchemasWith(SchemaOptions{}), ToolRead)
	if enum, ok := props["computer"].(map[string]any)["enum"].([]string); !ok || len(enum) != 2 {
		t.Fatalf("two-computer enum = %#v", props["computer"])
	}
	router.computers = append(router.computers, RemoteComputer{ID: "remote-3", Name: "laptop", Platform: "darwin"})
	props = schemaProps(t, GetToolSchemasWith(SchemaOptions{}), ToolRead)
	if _, exists := props["computer"].(map[string]any)["enum"]; exists {
		t.Fatalf("duplicate computer names should not constrain enum: %#v", props["computer"])
	}
}

func TestRemoteSignatureStableAndSorted(t *testing.T) {
	previous := GetRemoteRouter()
	t.Cleanup(func() { SetRemoteRouter(previous) })
	router := &fakeRemoteRouter{computers: []RemoteComputer{
		{ID: "2", Name: "zeta", Platform: "linux", CWD: "/z"},
		{ID: "1", Name: "alpha", Platform: "darwin", CWD: "/a"},
	}}
	SetRemoteRouter(router)
	sig := RemoteSignature()
	if sig == "" || !strings.Contains(sig, "alpha") || !strings.Contains(sig, "zeta") {
		t.Fatalf("signature = %q", sig)
	}
	router.computers[0], router.computers[1] = router.computers[1], router.computers[0]
	if got := RemoteSignature(); got != sig {
		t.Fatalf("signature order changed: %q != %q", got, sig)
	}
	SetRemoteRouter(nil)
	if RemoteSignature() != "" || HasRemoteComputers() {
		t.Fatal("nil router should report no remote computers")
	}
}

func TestToolAdapterRoutesRemoteCallsAndKeepsLocalWhenOmitted(t *testing.T) {
	previous := GetRemoteRouter()
	t.Cleanup(func() { SetRemoteRouter(previous) })
	router := &fakeRemoteRouter{
		computers: []RemoteComputer{{ID: "remote-1", Name: "laptop", Platform: "linux", CWD: "/home/laptop"}},
		result: toolresult.ToolResult{
			Success:  true,
			Output:   "remote-ok",
			Metadata: toolresult.ResultMetadata{Title: "Read"},
		},
	}
	SetRemoteRouter(router)

	local := &fakeLocalTool{name: ToolRead}
	schema := core.ToolSchema{
		Name: ToolRead,
		Definition: map[string]any{
			"type":       "object",
			"properties": map[string]any{"file_path": map[string]any{"type": "string"}},
		},
	}
	adapter := adaptTool(local, schema, func() string { return "/local" }, adaptConfig{})
	call := ai.ToolCall{ID: "call-1", Name: ToolRead, Input: `{"file_path":"notes.txt","computer":"laptop"}`}
	res, err := adapter.Run(context.Background(), call)
	if err != nil {
		t.Fatalf("remote Run: %v", err)
	}
	if local.calls != 0 {
		t.Fatalf("local tool ran %d times for remote call", local.calls)
	}
	if len(router.calls) != 1 || router.calls[0].computer != "laptop" || router.calls[0].tool != ToolRead {
		t.Fatalf("remote calls = %+v", router.calls)
	}
	if router.calls[0].params["file_path"] != "notes.txt" {
		t.Fatalf("remote params = %#v", router.calls[0].params)
	}
	if _, leaked := router.calls[0].params["computer"]; leaked {
		t.Fatalf("computer parameter leaked to remote tool: %#v", router.calls[0].params)
	}
	if got := res.Content.Text(); !strings.Contains(got, "remote-ok") {
		t.Fatalf("remote result content = %q", got)
	}

	// Omitting computer runs locally and never touches the remote router.
	local.calls, router.calls = 0, nil
	localRes, err := adapter.Run(context.Background(), ai.ToolCall{ID: "call-2", Name: ToolRead, Input: `{"file_path":"notes.txt"}`})
	if err != nil {
		t.Fatalf("local Run: %v", err)
	}
	if local.calls != 1 || len(router.calls) != 0 {
		t.Fatalf("local calls=%d remote calls=%d", local.calls, len(router.calls))
	}
	if got := localRes.Content.Text(); !strings.Contains(got, "local-ok") {
		t.Fatalf("local result content = %q", got)
	}

	// Router errors become tool errors for the model.
	router.err = errors.New("laptop offline")
	if _, err := adapter.Run(context.Background(), ai.ToolCall{ID: "call-3", Name: ToolRead, Input: `{"file_path":"x","computer":"laptop"}`}); err == nil || !strings.Contains(err.Error(), "laptop offline") {
		t.Fatalf("expected remote error, got %v", err)
	}

	// No router means the computer parameter cannot activate remote execution.
	SetRemoteRouter(nil)
	local.calls = 0
	if _, err := adapter.Run(context.Background(), ai.ToolCall{ID: "call-4", Name: ToolRead, Input: `{"file_path":"x","computer":"laptop"}`}); err == nil || !strings.Contains(err.Error(), "no remote computers are paired") {
		t.Fatalf("expected no-paired error, got %v", err)
	}
	if local.calls != 0 {
		t.Fatal("local tool ran when remote routing was unavailable")
	}
}

func TestNonRemoteCapableToolRejectsComputerParameter(t *testing.T) {
	previous := GetRemoteRouter()
	t.Cleanup(func() { SetRemoteRouter(previous) })
	router := &fakeRemoteRouter{computers: []RemoteComputer{{ID: "r", Name: "laptop"}}}
	SetRemoteRouter(router)
	local := &fakeLocalTool{name: ToolAskUserQuestion}
	schema := core.ToolSchema{Name: ToolAskUserQuestion, Definition: map[string]any{"type": "object", "properties": map[string]any{}}}
	adapter := adaptTool(local, schema, func() string { return "/local" }, adaptConfig{})
	if _, err := adapter.Run(context.Background(), ai.ToolCall{ID: "c", Name: ToolAskUserQuestion, Input: `{"computer":"laptop"}`}); err == nil || !strings.Contains(err.Error(), "cannot run on a remote computer") {
		t.Fatalf("expected remote-capability error, got %v", err)
	}
	if local.calls != 0 || len(router.calls) != 0 {
		t.Fatalf("unexpected execution local=%d remote=%d", local.calls, len(router.calls))
	}
}
