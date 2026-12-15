package opencodecompat

import (
	"slices"
	"testing"

	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestResolveProtocolTable(t *testing.T) {
	cases := []struct {
		name string
		npm  string
		api  string
		want Protocol
	}{
		{"openai-compatible", "@ai-sdk/openai-compatible", "https://api.example.test/v1", ProtocolOpenAICompatible},
		{"anthropic", "@ai-sdk/anthropic", "", ProtocolAnthropic},
		{"openai", "@ai-sdk/openai", "", ProtocolOpenAIResponses},
		{"google", "@ai-sdk/google", "", ProtocolGoogle},
		{"google-vertex", "@ai-sdk/google-vertex", "", ProtocolGoogleVertex},
		{"google-vertex-anthropic", "@ai-sdk/google-vertex/anthropic", "", ProtocolGoogleVertex},
		{"azure", "@ai-sdk/azure", "", ProtocolAzure},
		{"bedrock", "@ai-sdk/amazon-bedrock", "", ProtocolAmazonBedrock},
		{"unknown npm", "@ai-sdk/mistral", "https://api.mistral.test", ProtocolUnsupported},
		{"openrouter custom npm", "@openrouter/ai-sdk-provider", "https://openrouter.ai/api/v1", ProtocolUnsupported},
		{"empty", "", "", ProtocolUnsupported},
		{"api heuristic azure", "", "https://my-resource.openai.azure.com/openai/v1", ProtocolAzure},
		{"api heuristic vertex", "", "https://us-central1-aiplatform.googleapis.com", ProtocolGoogleVertex},
		{"api heuristic google", "", "https://generativelanguage.googleapis.com", ProtocolGoogle},
		{"api heuristic openai", "", "https://api.openai.com/v1", ProtocolOpenAIResponses},
		{"api heuristic anthropic", "", "https://api.anthropic.com", ProtocolAnthropic},
		{"api heuristic bedrock", "", "https://bedrock-runtime.us-east-1.amazonaws.com", ProtocolAmazonBedrock},
		{"api fallback compatible", "", "https://custom.example.test/v1", ProtocolOpenAICompatible},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveProtocol(tc.npm, tc.api); got != tc.want {
				t.Fatalf("ResolveProtocol(%q, %q) = %q, want %q", tc.npm, tc.api, got, tc.want)
			}
		})
	}
}

func TestProtocolSDKAPI(t *testing.T) {
	cases := map[Protocol]ai.API{
		ProtocolOpenAIChat:       ai.APIOpenAIChat,
		ProtocolOpenAIResponses:  ai.APIOpenAIResponses,
		ProtocolAnthropic:        ai.APIAnthropicMessages,
		ProtocolGoogle:           ai.APIGoogleGenAI,
		ProtocolGoogleVertex:     ai.APIGoogleVertex,
		ProtocolAzure:            ai.APIOpenAIResponses,
		ProtocolOpenAICompatible: ai.APIOpenAIChat,
		ProtocolAmazonBedrock:    "",
		ProtocolUnsupported:      "",
	}
	for protocol, want := range cases {
		if got := protocol.SDKAPI(); got != want {
			t.Errorf("%s.SDKAPI() = %q, want %q", protocol, got, want)
		}
	}
	if !ProtocolOpenAICompatible.Supported() || ProtocolUnsupported.Supported() || Protocol("").Supported() {
		t.Fatal("Supported() returned wrong values")
	}
}

func TestResolveProvider(t *testing.T) {
	c := fixtureCatalog(t)
	acme, _ := c.Provider("acme")

	plain := ResolveProvider(acme, nil, Auth{})
	if plain.ID != "acme" || plain.Name != "Acme AI" {
		t.Fatalf("identity = %+v", plain)
	}
	if plain.Protocol != ProtocolOpenAICompatible {
		t.Fatalf("protocol = %q", plain.Protocol)
	}
	if plain.BaseURL != "https://api.acme.test/v1" {
		t.Fatalf("baseURL = %q", plain.BaseURL)
	}
	if !slices.Equal(plain.EnvVars, []string{"ACME_API_KEY"}) {
		t.Fatalf("env = %v", plain.EnvVars)
	}
	if plain.ModelCount != 2 {
		t.Fatalf("model count = %d, want 2", plain.ModelCount)
	}
	if plain.Auth.Present() || len(plain.Headers) != 0 {
		t.Fatalf("unexpected auth/headers: %+v", plain)
	}

	cfg := &ProviderConfig{
		ID:   "acme",
		Name: "Acme via gateway",
		NPM:  "@ai-sdk/openai-compatible",
		Env:  []string{"GATEWAY_KEY"},
		Options: ProviderOptions{
			BaseURL: "https://gateway.example.test/v1",
			Headers: map[string]string{"X-Tenant": "san"},
		},
		Models: map[string]ModelConfig{
			"custom-model": {ID: "custom-model"},
		},
	}
	apiAuth := Auth{Type: AuthTypeAPI, Key: "sk-test"}
	resolved := ResolveProvider(acme, cfg, apiAuth)
	if resolved.Name != "Acme via gateway" {
		t.Fatalf("name = %q", resolved.Name)
	}
	if resolved.BaseURL != "https://gateway.example.test/v1" {
		t.Fatalf("baseURL = %q", resolved.BaseURL)
	}
	if !slices.Equal(resolved.EnvVars, []string{"GATEWAY_KEY"}) {
		t.Fatalf("env = %v", resolved.EnvVars)
	}
	if resolved.Headers["X-Tenant"] != "san" {
		t.Fatalf("headers = %v", resolved.Headers)
	}
	if resolved.Auth != apiAuth {
		t.Fatalf("auth = %+v", resolved.Auth)
	}
	if resolved.ModelCount != 3 {
		t.Fatalf("model count = %d, want 3", resolved.ModelCount)
	}

	cfg.Options.APIKey = "sk-config"
	fromConfig := ResolveProvider(acme, cfg, Auth{})
	if fromConfig.Auth.Type != AuthTypeAPI || fromConfig.Auth.Key != "sk-config" {
		t.Fatalf("config apiKey auth = %+v", fromConfig.Auth)
	}

	copilot, _ := c.Provider("github-copilot")
	if got := ResolveProvider(copilot, nil, Auth{}); got.Protocol != ProtocolOpenAICompatible || got.BaseURL != "https://api.githubcopilot.com" {
		t.Fatalf("copilot resolved = %+v", got)
	}
}
