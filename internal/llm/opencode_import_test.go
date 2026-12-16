package llm

import (
	"testing"

	"github.com/genai-io/san/internal/opencodecompat"
)

func TestImportOpenCodeProviders(t *testing.T) {
	catalog, err := opencodecompat.ParseCatalog([]byte(`{
		"test-compat": {
			"name": "Test Compat",
			"npm": "@ai-sdk/openai-compatible",
			"api": "https://compat.test/v1",
			"env": ["TEST_COMPAT_KEY"],
			"models": {
				"tool-model": {
					"name": "Tool Model",
					"tool_call": true,
					"limit": {"context": 128000, "output": 8192},
					"modalities": {"input": ["text"], "output": ["text"]}
				},
				"embed-model": {
					"name": "Embedding Model",
					"tool_call": false,
					"modalities": {"input": ["text"], "output": ["text"]}
				}
			}
		},
		"test-unsupported": {
			"name": "Unsupported",
			"npm": "not-a-known-provider",
			"api": "https://unsupported.test/v1",
			"models": {"m": {"tool_call": true}}
		},
		"deepseek": {
			"name": "Built-in DeepSeek",
			"npm": "@ai-sdk/openai-compatible",
			"api": "https://api.deepseek.com",
			"models": {"deepseek-chat": {"tool_call": true}}
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Unregister("test-compat", AuthAPIKey) })

	result, err := ImportOpenCodeProviders(opencodecompat.ImportOptions{
		Catalog:     catalog,
		WorkDir:     t.TempDir(),
		HomeDir:     t.TempDir(),
		AuthContent: `{"test-compat":{"type":"api","key":"secret"}}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Registered) != 1 || result.Registered[0] != "test-compat" {
		t.Fatalf("registered = %v, want test-compat", result.Registered)
	}
	if !contains(result.Skipped, "deepseek") {
		t.Fatalf("skipped = %v, want built-in deepseek skipped", result.Skipped)
	}
	if !contains(result.Unsupported, "test-unsupported") {
		t.Fatalf("unsupported = %v, want test-unsupported", result.Unsupported)
	}
	meta, ok := GetMeta("test-compat", AuthAPIKey)
	if !ok {
		t.Fatal("test-compat was not registered")
	}
	if !IsReady(meta) {
		t.Fatal("imported API key should make the provider ready")
	}
}

func TestEnsureOpenCodeProviders(t *testing.T) {
	EnsureOpenCodeProviders()
	for _, id := range []ProviderID{"opencode-go", "opencode"} {
		if _, ok := GetMeta(id, AuthAPIKey); !ok {
			t.Fatalf("%s was not registered by EnsureOpenCodeProviders", id)
		}
		if !IsProvider(id) {
			t.Fatalf("%s missing from provider display registry", id)
		}
	}
}

func TestOpenCodeHeaders(t *testing.T) {
	headers := openCodeHeaders("opencode-go", map[string]string{"X-Test": "yes"})
	if headers["X-Test"] != "yes" {
		t.Fatal("custom header was dropped")
	}
	if headers["x-opencode-session"] == "" || headers["x-opencode-client"] != "omnia-build" {
		t.Fatalf("OpenCode headers missing: %#v", headers)
	}
	if headers["User-Agent"] != "omnia-build/0.1" {
		t.Fatalf("User-Agent = %q", headers["User-Agent"])
	}
	other := openCodeHeaders("test-compat", nil)
	if _, ok := other["x-opencode-session"]; ok {
		t.Fatal("non-OpenCode provider received an OpenCode session header")
	}

	sessions := openCodeSessionHeaders("opencode-go")
	if sessions == nil {
		t.Fatal("opencode-go should provide conversation session headers")
	}
	if got := sessions("abc123")["x-opencode-session"]; got != "ses_abc123" {
		t.Fatalf("session header = %q, want ses_abc123", got)
	}
	if got := sessions("ses_already")["x-opencode-session"]; got != "ses_already" {
		t.Fatalf("existing prefix changed: %q", got)
	}
	if got := sessions("  ")["x-opencode-session"]; got != "" {
		t.Fatalf("empty session produced header %q", got)
	}
	if openCodeSessionHeaders("test-compat") != nil {
		t.Fatal("non-OpenCode provider should not add session headers")
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
