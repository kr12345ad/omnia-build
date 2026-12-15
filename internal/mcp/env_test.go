package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestExpandServerConfigFieldsAndDefaults(t *testing.T) {
	env := map[string]string{
		"TOKEN":  "s3cret",
		"ROOT":   "/opt/tools",
		"NESTED": "inner",
	}
	lookup := func(name string) string { return env[name] }
	cfg := ServerConfig{
		Command: "${ROOT}/bin/server",
		Args:    []string{"--token", "${TOKEN}", "--fallback", "${MISSING:-${NESTED}-default}", "${MISSING-empty}", "${MISSING}", `\${LITERAL}`, "script $1 ${1BAD}"},
		Env:     map[string]string{"A": "${TOKEN}", "B": "${UNSET:-fallback}"},
		URL:     "https://example.com/${TOKEN}",
		Headers: map[string]string{"Authorization": "Bearer ${TOKEN}", "X-Root": "${MISSING-/tmp}"},
	}
	got := expandServerConfigWith(cfg, lookup)
	if got.Command != "/opt/tools/bin/server" {
		t.Fatalf("Command = %q", got.Command)
	}
	wantArgs := []string{"--token", "s3cret", "--fallback", "inner-default", "empty", "", "${LITERAL}", "script $1 ${1BAD}"}
	if len(got.Args) != len(wantArgs) {
		t.Fatalf("Args = %#v, want %#v", got.Args, wantArgs)
	}
	for i := range wantArgs {
		if got.Args[i] != wantArgs[i] {
			t.Fatalf("Args[%d] = %q, want %q", i, got.Args[i], wantArgs[i])
		}
	}
	if got.Env["A"] != "s3cret" || got.Env["B"] != "fallback" {
		t.Fatalf("Env = %#v", got.Env)
	}
	if got.URL != "https://example.com/s3cret" {
		t.Fatalf("URL = %q", got.URL)
	}
	if got.Headers["Authorization"] != "Bearer s3cret" || got.Headers["X-Root"] != "/tmp" {
		t.Fatalf("Headers = %#v", got.Headers)
	}
}

func TestConfigLoaderExpandsEnvOnce(t *testing.T) {
	base := t.TempDir()
	loader := NewConfigLoaderForTest(base)
	path := loader.FilePath(ScopeUser)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{"mcpServers":{"demo":{"type":"http","url":"https://example.com/${MCP_ENV_TEST_TOKEN}","headers":{"Authorization":"Bearer ${MCP_ENV_TEST_TOKEN}","X-Default":"${MCP_ENV_TEST_UNSET:-fallback}"}}}}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_ENV_TEST_TOKEN", "abc123")
	t.Setenv("MCP_ENV_TEST_UNSET", "")
	servers, err := loader.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	cfg := servers["demo"]
	if cfg.URL != "https://example.com/abc123" || cfg.Headers["Authorization"] != "Bearer abc123" || cfg.Headers["X-Default"] != "fallback" {
		t.Fatalf("expanded config = %#v", cfg)
	}

	// Saving another server must keep the original placeholder text on disk.
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk MCPConfig
	if err := json.Unmarshal(encoded, &onDisk); err != nil {
		t.Fatal(err)
	}
	if onDisk.MCPServers["demo"].URL != "https://example.com/${MCP_ENV_TEST_TOKEN}" {
		t.Fatalf("on-disk URL changed: %#v", onDisk.MCPServers["demo"])
	}
	if err := loader.SaveServer("second", ServerConfig{Command: "echo"}, ScopeUser); err != nil {
		t.Fatal(err)
	}
	encoded, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &onDisk); err != nil {
		t.Fatal(err)
	}
	if onDisk.MCPServers["demo"].URL != "https://example.com/${MCP_ENV_TEST_TOKEN}" {
		t.Fatalf("SaveServer expanded the stored config: %#v", onDisk.MCPServers["demo"])
	}
}
