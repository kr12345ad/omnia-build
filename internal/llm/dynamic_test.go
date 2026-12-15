package llm

import (
	"context"
	"math"
	"testing"

	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestRegisterDynamicProvider(t *testing.T) {
	const id = ProviderID("dynamic-test")
	t.Cleanup(func() { Unregister(id, AuthAPIKey) })

	model := ai.Model{
		ID:            "dynamic-test-model",
		API:           ai.APIOpenAIChat,
		ContextWindow: 128_000,
		MaxOutput:     8_192,
		Pricing:       ai.Pricing{Input: 1, Output: 2, Currency: ai.USD},
	}
	err := RegisterDynamic(DynamicSpec{
		ID:       string(id),
		Name:     "Dynamic Test",
		Protocol: ai.APIOpenAIChat,
		BaseURL:  "https://dynamic.test/v1",
		APIKey:   "test-key",
		Models:   []ai.Model{model},
		Order:    90,
	})
	if err != nil {
		t.Fatal(err)
	}

	meta, ok := GetMeta(id, AuthAPIKey)
	if !ok {
		t.Fatal("dynamic provider was not registered")
	}
	if !IsReady(meta) {
		t.Fatal("dynamic provider with an API key should be ready")
	}
	if meta.Provider != id || meta.AuthMethod != AuthAPIKey {
		t.Fatalf("meta identity = %s:%s", meta.Provider, meta.AuthMethod)
	}

	provider, err := GetProvider(context.Background(), id, AuthAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := provider.Name(), "dynamic-test:api_key"; got != want {
		t.Fatalf("provider name = %q, want %q", got, want)
	}

	cost, ok := EstimateCost(id, AuthAPIKey, "dynamic-test-model", Usage{Input: 1_000_000, Output: 500_000})
	if !ok {
		t.Fatal("dynamic provider pricing was not registered")
	}
	if math.Abs(cost.Amount-2) > 1e-9 || cost.Currency != CurrencyUSD {
		t.Fatalf("cost = %+v, want 2 USD", cost)
	}
}

func TestRegisterDynamicProviderEnvCredential(t *testing.T) {
	const id = ProviderID("dynamic-env-test")
	t.Cleanup(func() { Unregister(id, AuthAPIKey) })
	t.Setenv("DYNAMIC_ENV_TEST_KEY", "env-key")

	if err := RegisterDynamic(DynamicSpec{
		ID:       string(id),
		Name:     "Dynamic Env Test",
		Protocol: ai.APIOpenAIChat,
		BaseURL:  "https://dynamic-env.test/v1",
		EnvVars:  []string{"DYNAMIC_ENV_TEST_KEY"},
	}); err != nil {
		t.Fatal(err)
	}
	meta, ok := GetMeta(id, AuthAPIKey)
	if !ok {
		t.Fatal("dynamic provider was not registered")
	}
	if !IsReady(meta) {
		t.Fatal("dynamic provider with an env credential should be ready")
	}
}

func TestRegisterDynamicProviderRejectsDuplicate(t *testing.T) {
	err := RegisterDynamic(DynamicSpec{
		ID:       string(DeepSeek),
		Name:     "Duplicate DeepSeek",
		Protocol: ai.APIOpenAIChat,
		BaseURL:  "https://duplicate.test/v1",
		APIKey:   "key",
	})
	if err == nil {
		t.Fatal("expected duplicate registration to fail")
	}
}

func TestRegisterDynamicProviderRejectsMissingEndpoint(t *testing.T) {
	err := RegisterDynamic(DynamicSpec{
		ID:       "dynamic-empty",
		Name:     "Dynamic Empty",
		Protocol: ai.APIOpenAIChat,
	})
	if err == nil {
		t.Fatal("expected an empty OpenAI-compatible provider to fail")
	}
}
