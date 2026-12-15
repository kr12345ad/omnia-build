package opencodecompat

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/genai-io/sdk-go/pkg/ai"
)

func fixtureImport(t *testing.T) *Plan {
	t.Helper()
	plan, err := Import(ImportOptions{
		Catalog:     fixtureCatalog(t),
		ConfigPaths: []string{filepath.Join("testdata", "opencode.jsonc")},
		AuthPath:    filepath.Join("testdata", "auth.json"),
		Getenv:      emptyGetenv,
	})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	return plan
}

func TestImportPlanFixture(t *testing.T) {
	configPath := filepath.Join("testdata", "opencode.jsonc")
	authPath := filepath.Join("testdata", "auth.json")
	configBefore, _ := os.ReadFile(configPath)
	authBefore, _ := os.ReadFile(authPath)

	plan := fixtureImport(t)
	if plan.DefaultModel != "acme/acme-large" || plan.SmallModel != "acme/acme-small" {
		t.Fatalf("model defaults = %q / %q", plan.DefaultModel, plan.SmallModel)
	}
	if !slices.Equal(plan.ConfigFiles, []string{configPath}) || plan.AuthSource != authPath {
		t.Fatalf("sources = %v / %q", plan.ConfigFiles, plan.AuthSource)
	}
	// 10 catalog providers + 1 custom provider - 1 disabled = 10.
	if len(plan.Providers) != 10 {
		t.Fatalf("providers = %d, want 10", len(plan.Providers))
	}
	if slices.ContainsFunc(plan.Providers, func(p ProviderSpec) bool { return p.ID == "disabled-one" }) {
		t.Fatal("disabled-one should have been filtered out")
	}

	acme, ok := plan.Provider("acme")
	if !ok {
		t.Fatal("acme missing")
	}
	if acme.Protocol != ProtocolOpenAICompatible || acme.Source != "catalog+config" {
		t.Fatalf("acme protocol/source = %q / %q", acme.Protocol, acme.Source)
	}
	if acme.BaseURL != "https://gateway.acme.test/v1" {
		t.Fatalf("acme baseURL = %q", acme.BaseURL)
	}
	if acme.Headers["X-Tenant"] != "san-test" || acme.Headers["Authorization"] != "Bearer config-secret" {
		t.Fatalf("acme headers = %v", acme.Headers)
	}
	if acme.Auth.Type != AuthTypeAPI || acme.Auth.Key != "sk-acme-secret" {
		t.Fatalf("acme auth = %+v", acme.Auth)
	}
	if acme.ModelCount != 2 || len(acme.Models) != 2 {
		t.Fatalf("acme models = %d/%d", acme.ModelCount, len(acme.Models))
	}
	large := findModel(t, acme.Models, "acme-large")
	if large.Name != "Acme Large (Override)" {
		t.Fatalf("acme-large name = %q", large.Name)
	}
	if large.Limit.Context != 256000 || large.Limit.Output != 8192 {
		t.Fatalf("acme-large limit = %+v, want override context and preserved output", large.Limit)
	}
	if large.Cost.Input != 1.5 || large.Cost.Output != 4.5 || large.Cost.CacheRead != 0.15 {
		t.Fatalf("acme-large cost = %+v", large.Cost)
	}
	if large.Options["reasoningEffort"] != "high" {
		t.Fatalf("acme-large options = %v", large.Options)
	}

	anthropic, _ := plan.Provider("anthropic")
	if anthropic.Protocol != ProtocolAnthropic || anthropic.Auth.Present() {
		t.Fatalf("anthropic = %+v", anthropic)
	}
	openai, _ := plan.Provider("openai")
	if openai.Protocol != ProtocolOpenAIResponses {
		t.Fatalf("openai protocol = %q", openai.Protocol)
	}
	if openai.Auth.Type != AuthTypeOAuth || openai.Auth.Access != "access-secret" ||
		openai.Auth.Refresh != "refresh-secret" || openai.Auth.Expires != 1799999999000 ||
		openai.Auth.AccountID != "acct-123" {
		t.Fatalf("openai oauth auth = %+v", openai.Auth)
	}
	gpt := findModel(t, openai.Models, "gpt-x")
	if gpt.Limit.Context != 400000 || gpt.Limit.Output != 32768 {
		t.Fatalf("gpt-x limit = %+v, want preserved context and overridden output", gpt.Limit)
	}

	for id, want := range map[string]Protocol{
		"google-vertex":      ProtocolGoogleVertex,
		"azure":              ProtocolAzure,
		"amazon-bedrock":     ProtocolAmazonBedrock,
		"github-copilot":     ProtocolOpenAICompatible,
		"google":             ProtocolGoogle,
		"unsupported-vendor": ProtocolUnsupported,
	} {
		spec, ok := plan.Provider(id)
		if !ok {
			t.Fatalf("%s missing from plan", id)
		}
		if spec.Protocol != want {
			t.Errorf("%s protocol = %q, want %q", id, spec.Protocol, want)
		}
	}

	vertex, _ := plan.Provider("google-vertex")
	if !slices.Equal(vertex.EnvVars, []string{"GOOGLE_VERTEX_PROJECT", "GOOGLE_VERTEX_LOCATION", "GOOGLE_APPLICATION_CREDENTIALS"}) {
		t.Fatalf("vertex env = %v", vertex.EnvVars)
	}
	copilot, _ := plan.Provider("github-copilot")
	if copilot.BaseURL != "https://api.githubcopilot.com" || copilot.Headers["X-Copilot-Client"] != "san" {
		t.Fatalf("copilot endpoint/headers = %q / %v", copilot.BaseURL, copilot.Headers)
	}
	if copilot.Auth.Type != AuthTypeWellKnown || copilot.Auth.Key != "wk-key-secret" ||
		copilot.Auth.Token != "wk-token-secret" {
		t.Fatalf("copilot auth = %+v", copilot.Auth)
	}
	unsupported, _ := plan.Provider("unsupported-vendor")
	if unsupported.Supported() {
		t.Fatal("unsupported-vendor should not be Supported")
	}

	gateway, ok := plan.Provider("my-gateway")
	if !ok {
		t.Fatal("my-gateway custom provider missing")
	}
	if gateway.Source != "config" || gateway.Name != "My Gateway" || gateway.Protocol != ProtocolOpenAICompatible {
		t.Fatalf("my-gateway = %+v", gateway)
	}
	if gateway.BaseURL != "https://gateway.example.test/v1" || gateway.Headers["X-Gateway"] != "1" {
		t.Fatalf("my-gateway endpoint/headers = %q / %v", gateway.BaseURL, gateway.Headers)
	}
	if !slices.Equal(gateway.EnvVars, []string{"MY_GATEWAY_KEY"}) {
		t.Fatalf("my-gateway env = %v", gateway.EnvVars)
	}
	if gateway.Auth.Type != AuthTypeAPI || gateway.Auth.Key != "sk-config-secret" {
		t.Fatalf("my-gateway auth from config apiKey = %+v", gateway.Auth)
	}
	if gateway.ModelCount != 1 {
		t.Fatalf("my-gateway model count = %d", gateway.ModelCount)
	}
	gwModel := findModel(t, gateway.Models, "gw-model")
	if !gwModel.ToolCall || gwModel.Reasoning || gwModel.Limit.Context != 64000 ||
		gwModel.Limit.Output != 4096 || gwModel.Options["temperature"] != 0.2 {
		t.Fatalf("gw-model = %+v", gwModel)
	}

	// The import is strictly read-only.
	configAfter, _ := os.ReadFile(configPath)
	authAfter, _ := os.ReadFile(authPath)
	if !slices.Equal(configBefore, configAfter) || !slices.Equal(authBefore, authAfter) {
		t.Fatal("Import modified OpenCode config or auth fixtures")
	}
}

func TestPlanRedaction(t *testing.T) {
	plan := fixtureImport(t)
	redacted := plan.Redacted()
	acme, _ := redacted.Provider("acme")
	if acme.Auth.Key != "" || acme.Auth.Present() {
		t.Fatalf("redacted acme auth = %+v", acme.Auth)
	}
	if acme.Headers["Authorization"] != "[REDACTED]" || acme.Headers["X-Tenant"] != "san-test" {
		t.Fatalf("redacted acme headers = %v", acme.Headers)
	}
	gateway, _ := redacted.Provider("my-gateway")
	if gateway.Auth.Key != "" || gateway.Options.APIKey != "" {
		t.Fatalf("redacted gateway leaked credential: %+v", gateway)
	}
	openai, _ := redacted.Provider("openai")
	if openai.Auth.Access != "" || openai.Auth.Refresh != "" || openai.Auth.AccountID != "" {
		t.Fatalf("redacted openai oauth = %+v", openai.Auth)
	}
	// Redacted returns a deep copy; the original plan keeps its credentials.
	original, _ := plan.Provider("acme")
	if original.Auth.Key != "sk-acme-secret" || original.Headers["Authorization"] != "Bearer config-secret" {
		t.Fatalf("Redacted mutated original plan: %+v", original)
	}
}

func TestImportEnabledAndDisabledProviders(t *testing.T) {
	plan, err := Import(ImportOptions{
		Catalog:     fixtureCatalog(t),
		ConfigPaths: []string{filepath.Join("testdata", "enabled.json")},
		AuthContent: "{}",
	})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if len(plan.Providers) != 2 || plan.Providers[0].ID != "acme" || plan.Providers[1].ID != "amazon-bedrock" {
		t.Fatalf("providers = %+v, want acme and amazon-bedrock", plan.Providers)
	}
	if _, ok := plan.Provider("anthropic"); ok {
		t.Fatal("disabled provider anthropic should not be planned")
	}
	if _, ok := plan.Provider("github-copilot"); ok {
		t.Fatal("provider missing from enabled_providers should not be planned")
	}
}

func TestImportMalformedConfig(t *testing.T) {
	path := filepath.Join("testdata", "malformed.json")
	plan, err := Import(ImportOptions{
		Catalog:     fixtureCatalog(t),
		ConfigPaths: []string{path},
		AuthContent: "{}",
	})
	if err == nil {
		t.Fatal("Import(malformed config) error = nil, want error")
	}
	if plan != nil {
		t.Fatalf("plan = %+v, want nil on error", plan)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error does not name config path: %v", err)
	}
	if strings.Contains(err.Error(), "sk-super-secret-value") {
		t.Fatalf("error leaked config secret: %v", err)
	}
}

func TestImportDefaultPaths(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	work := filepath.Join(root, "work")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".config", "opencode", "opencode.json"),
		`{"provider":{"acme":{"options":{"headers":{"X-Global":"1"}}}}}`)
	write(filepath.Join(home, ".local", "share", "opencode", "auth.json"),
		`{"acme":{"type":"api","key":"sk-home-acme"}}`)
	write(filepath.Join(work, ".opencode", "opencode.jsonc"),
		`{"model":"acme/acme-large","provider":{"acme":{"options":{"baseURL":"https://project.acme.test/v1"}}}}`)

	plan, err := Import(ImportOptions{
		Catalog: fixtureCatalog(t),
		WorkDir: work,
		HomeDir: home,
		Getenv:  emptyGetenv,
	})
	if err != nil {
		t.Fatalf("Import default paths: %v", err)
	}
	if len(plan.ConfigFiles) != 2 {
		t.Fatalf("config files = %v, want global+project", plan.ConfigFiles)
	}
	if plan.AuthSource != DefaultAuthPath(home) {
		t.Fatalf("auth source = %q", plan.AuthSource)
	}
	if plan.DefaultModel != "acme/acme-large" {
		t.Fatalf("default model = %q", plan.DefaultModel)
	}
	acme, _ := plan.Provider("acme")
	if acme.BaseURL != "https://project.acme.test/v1" || acme.Headers["X-Global"] != "1" {
		t.Fatalf("merged acme endpoint/headers = %q / %v", acme.BaseURL, acme.Headers)
	}
	if acme.Auth.Key != "sk-home-acme" {
		t.Fatalf("acme auth = %+v", acme.Auth)
	}
}

func TestProviderSpecDynamicRegistrationHelpers(t *testing.T) {
	plan := fixtureImport(t)

	acme, _ := plan.Provider("acme")
	vendor, err := acme.CatalogVendor()
	if err != nil {
		t.Fatalf("CatalogVendor(acme): %v", err)
	}
	if vendor.ID != "acme" || vendor.DisplayName != "acme" && vendor.DisplayName != "Acme AI" {
		t.Fatalf("vendor identity = %+v", vendor)
	}
	if vendor.API != ai.APIOpenAIChat {
		t.Fatalf("vendor API = %q, want %q", vendor.API, ai.APIOpenAIChat)
	}
	if vendor.BaseURL != acme.BaseURL {
		t.Fatalf("vendor baseURL = %q", vendor.BaseURL)
	}
	if !slices.Equal(vendor.KeyEnv, acme.EnvVars) {
		t.Fatalf("vendor KeyEnv = %v", vendor.KeyEnv)
	}
	if vendor.Headers["X-Tenant"] != "san-test" {
		t.Fatalf("vendor headers = %v", vendor.Headers)
	}
	if _, ok := vendor.Compat.(ai.OpenAIChatCompat); !ok {
		t.Fatalf("vendor Compat = %T, want ai.OpenAIChatCompat", vendor.Compat)
	}

	cfg, err := acme.EndpointConfig("sk-runtime-key")
	if err != nil {
		t.Fatalf("EndpointConfig(acme): %v", err)
	}
	if cfg.ID != "acme" || cfg.BaseURL != acme.BaseURL || cfg.APIKey != "sk-runtime-key" || cfg.API != ai.APIOpenAIChat {
		t.Fatalf("endpoint config = %+v", cfg)
	}
	if len(cfg.Models) != 2 {
		t.Fatalf("endpoint models = %d, want 2", len(cfg.Models))
	}
	var large *ai.Model
	for i := range cfg.Models {
		if cfg.Models[i].ID == "acme-large" {
			large = &cfg.Models[i]
		}
	}
	if large == nil {
		t.Fatal("acme-large missing from endpoint models")
	}
	if large.ContextWindow != 256000 || large.MaxOutput != 8192 {
		t.Fatalf("ai model limits = %d/%d", large.ContextWindow, large.MaxOutput)
	}
	if large.Pricing.Currency != ai.USD || large.Pricing.Input != 1.5 || large.Pricing.CacheRead != 0.15 {
		t.Fatalf("ai model pricing = %+v", large.Pricing)
	}
	if !large.Accepts(ai.ModalityText) || !large.Accepts(ai.ModalityImage) {
		t.Fatalf("ai model modalities = %v", large.Input)
	}

	openai, _ := plan.Provider("openai")
	openaiVendor, err := openai.CatalogVendor()
	if err != nil || openaiVendor.API != ai.APIOpenAIResponses {
		t.Fatalf("openai vendor = %+v, err = %v", openaiVendor, err)
	}
	anthropic, _ := plan.Provider("anthropic")
	anthropicVendor, err := anthropic.CatalogVendor()
	if err != nil || anthropicVendor.API != ai.APIAnthropicMessages {
		t.Fatalf("anthropic vendor = %+v, err = %v", anthropicVendor, err)
	}
	vertex, _ := plan.Provider("google-vertex")
	vertexVendor, err := vertex.CatalogVendor()
	if err != nil || vertexVendor.API != ai.APIGoogleVertex {
		t.Fatalf("vertex vendor = %+v, err = %v", vertexVendor, err)
	}
	azure, _ := plan.Provider("azure")
	azureVendor, err := azure.CatalogVendor()
	if err != nil || azureVendor.API != ai.APIOpenAIResponses {
		t.Fatalf("azure vendor = %+v, err = %v", azureVendor, err)
	}

	bedrock, _ := plan.Provider("amazon-bedrock")
	if _, err := bedrock.CatalogVendor(); err == nil {
		t.Fatal("CatalogVendor(bedrock) error = nil, want no-driver error")
	}
	if _, err := bedrock.EndpointConfig(""); err == nil {
		t.Fatal("EndpointConfig(bedrock) error = nil, want no-driver error")
	}
	unsupported, _ := plan.Provider("unsupported-vendor")
	if _, err := unsupported.CatalogVendor(); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("CatalogVendor(unsupported) err = %v", err)
	}
}

func findModel(t *testing.T, models []CatalogModel, id string) CatalogModel {
	t.Helper()
	for _, m := range models {
		if m.ID == id {
			return m
		}
	}
	t.Fatalf("model %q missing", id)
	return CatalogModel{}
}
