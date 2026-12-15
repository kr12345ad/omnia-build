package opencodecompat

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func fixtureCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := LoadCatalogFile(filepath.Join("testdata", "catalog.json"))
	if err != nil {
		t.Fatalf("LoadCatalogFile(testdata/catalog.json): %v", err)
	}
	return c
}

func TestParseCatalogFixture(t *testing.T) {
	c := fixtureCatalog(t)
	if c.ProviderCount() != 10 {
		t.Fatalf("ProviderCount = %d, want 10", c.ProviderCount())
	}
	if c.ModelCount() != 11 {
		t.Fatalf("ModelCount = %d, want 11", c.ModelCount())
	}
	acme, ok := c.Provider("acme")
	if !ok {
		t.Fatal("acme provider missing")
	}
	if acme.ID != "acme" || acme.Name != "Acme AI" || acme.NPM != "@ai-sdk/openai-compatible" {
		t.Fatalf("unexpected acme metadata: %+v", acme)
	}
	if acme.API != "https://api.acme.test/v1" {
		t.Fatalf("acme API = %q", acme.API)
	}
	if !slices.Equal(acme.Env, []string{"ACME_API_KEY"}) {
		t.Fatalf("acme env = %v", acme.Env)
	}
	if acme.Doc != "https://docs.acme.test/models" {
		t.Fatalf("acme doc = %q", acme.Doc)
	}
	large, ok := acme.Models["acme-large"]
	if !ok {
		t.Fatal("acme-large missing")
	}
	if large.ID != "acme-large" || large.Name != "Acme Large" {
		t.Fatalf("unexpected model identity: %+v", large)
	}
	if !large.ToolCall || !large.Reasoning || !large.Temperature {
		t.Fatalf("model capability flags not parsed: %+v", large)
	}
	if large.Limit.Context != 128000 || large.Limit.Output != 8192 {
		t.Fatalf("limit = %+v", large.Limit)
	}
	if large.Cost.Input != 1.5 || large.Cost.Output != 4.5 || large.Cost.CacheRead != 0.15 {
		t.Fatalf("cost = %+v", large.Cost)
	}
	if !slices.Equal(large.Modalities.Input, []string{"text", "image"}) ||
		!slices.Equal(large.Modalities.Output, []string{"text"}) {
		t.Fatalf("modalities = %+v", large.Modalities)
	}
	if len(large.ReasoningOptions) != 2 || large.ReasoningOptions[1].Type != "effort" ||
		!slices.Equal(large.ReasoningOptions[1].Values, []string{"low", "medium", "high"}) {
		t.Fatalf("reasoning options = %+v", large.ReasoningOptions)
	}
}

func TestParseCatalogSanTrimmedShape(t *testing.T) {
	c, err := LoadCatalogFile(filepath.Join("testdata", "trimmed_snapshot.json"))
	if err != nil {
		t.Fatalf("LoadCatalogFile(trimmed_snapshot.json): %v", err)
	}
	if c.ProviderCount() != 2 || c.ModelCount() != 2 {
		t.Fatalf("counts = %d providers, %d models", c.ProviderCount(), c.ModelCount())
	}
	anthropic, ok := c.Provider("anthropic")
	if !ok {
		t.Fatal("anthropic missing")
	}
	// Trimmed rows carry no provider metadata; the loader must not invent it.
	if anthropic.NPM != "" || anthropic.Env != nil {
		t.Fatalf("trimmed provider gained metadata: %+v", anthropic)
	}
	model, ok := anthropic.Models["claude-x"]
	if !ok || model.ID != "claude-x" || model.Name != "Claude X" {
		t.Fatalf("claude-x = %+v, ok=%v", model, ok)
	}
	if got := ResolveProvider(anthropic, nil, Auth{}).Protocol; got != ProtocolAnthropic {
		t.Fatalf("anthropic protocol = %q, want %q", got, ProtocolAnthropic)
	}
	deepseek, _ := c.Provider("deepseek")
	if got := ResolveProvider(deepseek, nil, Auth{}).Protocol; got != ProtocolOpenAIChat {
		t.Fatalf("deepseek protocol = %q, want %q", got, ProtocolOpenAIChat)
	}
}

func TestParseSanEmbeddedSnapshotFile(t *testing.T) {
	path := filepath.Join("..", "llm", "data", "models.dev.json")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("San embedded snapshot not present: %v", err)
	}
	c, err := LoadCatalogFile(path)
	if err != nil {
		t.Fatalf("LoadCatalogFile(%s): %v", path, err)
	}
	if c.ProviderCount() == 0 || c.ModelCount() == 0 {
		t.Fatalf("San snapshot parsed empty: %d providers, %d models", c.ProviderCount(), c.ModelCount())
	}
	openai, ok := c.Provider("openai")
	if !ok {
		t.Fatal("openai missing from San snapshot")
	}
	if got := ResolveProvider(openai, nil, Auth{}).Protocol; got != ProtocolOpenAIResponses {
		t.Fatalf("openai protocol = %q", got)
	}
}

func TestEmbeddedCatalogCoverage(t *testing.T) {
	c := EmbeddedCatalog()
	if c.ProviderCount() != 330 {
		t.Fatalf("ProviderCount = %d, want 330", c.ProviderCount())
	}
	if c.ModelCount() != 10125 {
		t.Fatalf("ModelCount = %d, want 10125", c.ModelCount())
	}
	apiCount := 0
	compatibleNPM := 0
	for _, p := range c.Providers {
		if p.API != "" {
			apiCount++
		}
		if p.NPM == "@ai-sdk/openai-compatible" {
			compatibleNPM++
			if got := ResolveProvider(p, nil, Auth{}).Protocol; got != ProtocolOpenAICompatible {
				t.Fatalf("provider %s (%s) resolved to %q, want %q", p.ID, p.NPM, got, ProtocolOpenAICompatible)
			}
		}
	}
	if compatibleNPM != 289 {
		t.Fatalf("@ai-sdk/openai-compatible providers = %d, want 289", compatibleNPM)
	}
	if apiCount != 305 {
		t.Fatalf("providers with API base URL = %d, want 305", apiCount)
	}

	counts := c.ProtocolCounts()
	want := map[Protocol]int{
		ProtocolOpenAICompatible: 289,
		ProtocolAnthropic:        9,
		ProtocolOpenAIResponses:  7,
		ProtocolAzure:            2,
		ProtocolGoogle:           1,
		ProtocolGoogleVertex:     2,
		ProtocolAmazonBedrock:    1,
		ProtocolUnsupported:      19,
	}
	for protocol, n := range want {
		if counts[protocol] != n {
			t.Errorf("protocol %s count = %d, want %d", protocol, counts[protocol], n)
		}
	}
	if counts[ProtocolOpenAIChat] != 0 {
		t.Errorf("openai-chat count = %d, want 0", counts[ProtocolOpenAIChat])
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	if total != 330 {
		t.Fatalf("protocol count total = %d, want 330", total)
	}

	specific := map[string]Protocol{
		"openai":                  ProtocolOpenAIResponses,
		"anthropic":               ProtocolAnthropic,
		"google":                  ProtocolGoogle,
		"google-vertex":           ProtocolGoogleVertex,
		"google-vertex-anthropic": ProtocolGoogleVertex,
		"azure":                   ProtocolAzure,
		"amazon-bedrock":          ProtocolAmazonBedrock,
		"github-copilot":          ProtocolOpenAICompatible,
		"openrouter":              ProtocolUnsupported,
	}
	for id, protocol := range specific {
		p, ok := c.Provider(id)
		if !ok {
			t.Errorf("provider %s missing", id)
			continue
		}
		if got := ResolveProvider(p, nil, Auth{}).Protocol; got != protocol {
			t.Errorf("%s protocol = %q, want %q", id, got, protocol)
		}
	}

	anthropic, _ := c.Provider("anthropic")
	model, ok := anthropic.Models["claude-sonnet-5"]
	if !ok {
		t.Fatal("claude-sonnet-5 missing from embedded snapshot")
	}
	if model.Limit.Context != 1000000 || model.Limit.Output != 128000 {
		t.Fatalf("claude-sonnet-5 limit = %+v", model.Limit)
	}
	if model.Cost.Input != 2 || model.Cost.Output != 10 ||
		model.Cost.CacheRead != 0.2 || model.Cost.CacheWrite != 2.5 {
		t.Fatalf("claude-sonnet-5 cost = %+v", model.Cost)
	}
	if !model.ToolCall || !model.Reasoning ||
		!slices.Equal(model.Modalities.Input, []string{"text", "image", "pdf"}) {
		t.Fatalf("claude-sonnet-5 metadata = %+v", model)
	}
}

func TestEmbeddedCatalogCloneIsolation(t *testing.T) {
	first := EmbeddedCatalog()
	first.Providers["anthropic"].Env[0] = "MUTATED"
	delete(first.Providers, "openai")
	second := EmbeddedCatalog()
	if _, ok := second.Provider("openai"); !ok {
		t.Fatal("mutating one EmbeddedCatalog copy affected the cached catalog")
	}
	anthropic, _ := second.Provider("anthropic")
	if anthropic.Env[0] != "ANTHROPIC_API_KEY" {
		t.Fatalf("mutating one EmbeddedCatalog copy affected cached env: %v", anthropic.Env)
	}
}

func TestParseCatalogErrors(t *testing.T) {
	cases := map[string]string{
		"null":      "null",
		"array":     "[]",
		"truncated": `{"acme":{"models":`,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCatalog([]byte(data)); err == nil {
				t.Fatal("ParseCatalog() error = nil, want error")
			}
		})
	}
}
