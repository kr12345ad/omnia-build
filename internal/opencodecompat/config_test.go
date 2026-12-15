package opencodecompat

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseConfigJSONCFixture(t *testing.T) {
	path := filepath.Join("testdata", "opencode.jsonc")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfigJSONC(data, path)
	if err != nil {
		t.Fatalf("ParseConfigJSONC: %v", err)
	}
	if cfg.Model != "acme/acme-large" || cfg.SmallModel != "acme/acme-small" {
		t.Fatalf("model fields = %q / %q", cfg.Model, cfg.SmallModel)
	}
	if !slices.Equal(cfg.DisabledProviders, []string{"disabled-one"}) {
		t.Fatalf("disabled providers = %v", cfg.DisabledProviders)
	}
	if len(cfg.Providers) != 4 {
		t.Fatalf("providers = %d, want 4", len(cfg.Providers))
	}
	acme := cfg.Providers["acme"]
	if acme.Options.BaseURL != "https://gateway.acme.test/v1" {
		t.Fatalf("acme baseURL = %q", acme.Options.BaseURL)
	}
	if acme.Options.Headers["X-Tenant"] != "san-test" ||
		acme.Options.Headers["Authorization"] != "Bearer config-secret" {
		t.Fatalf("acme headers = %v", acme.Options.Headers)
	}
	large := acme.Models["acme-large"]
	if large.Name != "Acme Large (Override)" {
		t.Fatalf("acme-large name = %q", large.Name)
	}
	if large.Limit == nil || large.Limit.Context != 256000 {
		t.Fatalf("acme-large limit = %+v", large.Limit)
	}
	if large.Options["reasoningEffort"] != "high" {
		t.Fatalf("acme-large options = %v", large.Options)
	}

	gateway := cfg.Providers["my-gateway"]
	if gateway.NPM != "@ai-sdk/openai-compatible" || gateway.Name != "My Gateway" {
		t.Fatalf("my-gateway = %+v", gateway)
	}
	if !slices.Equal(gateway.Env, []string{"MY_GATEWAY_KEY"}) {
		t.Fatalf("my-gateway env = %v", gateway.Env)
	}
	if gateway.Options.BaseURL != "https://gateway.example.test/v1" ||
		gateway.Options.APIKey != "sk-config-secret" ||
		gateway.Options.Headers["X-Gateway"] != "1" {
		t.Fatalf("my-gateway options = %+v", gateway.Options)
	}
	gwModel := gateway.Models["gw-model"]
	if gwModel.Name != "Gateway Model" || gwModel.ToolCall == nil || !*gwModel.ToolCall ||
		gwModel.Reasoning == nil || *gwModel.Reasoning {
		t.Fatalf("gw-model flags = %+v", gwModel)
	}
	if gwModel.Limit == nil || gwModel.Limit.Context != 64000 || gwModel.Limit.Output != 4096 {
		t.Fatalf("gw-model limit = %+v", gwModel.Limit)
	}
	if gwModel.Cost == nil || gwModel.Cost.Input != 0 || gwModel.Cost.Output != 0 {
		t.Fatalf("gw-model cost = %+v", gwModel.Cost)
	}
	if gwModel.Modalities == nil || !slices.Equal(gwModel.Modalities.Input, []string{"text"}) {
		t.Fatalf("gw-model modalities = %+v", gwModel.Modalities)
	}
	if gwModel.Options["temperature"] != 0.2 {
		t.Fatalf("gw-model options = %v", gwModel.Options)
	}
}

func TestParseConfigJSONCCommentsInStrings(t *testing.T) {
	data := []byte(`{
		// line comment
		"provider": {
			"acme": {
				"name": "http://not-a-comment.test/*also-not*/",
				"options": {
					"baseURL": "https://api.example.test/v1", // trailing comment
					"headers": {"X-Test": "a//b"},
				},
			},
		},
	}`)
	cfg, err := ParseConfigJSONC(data, "inline.jsonc")
	if err != nil {
		t.Fatalf("ParseConfigJSONC: %v", err)
	}
	acme := cfg.Providers["acme"]
	if acme.Name != "http://not-a-comment.test/*also-not*/" {
		t.Fatalf("string value mangled: %q", acme.Name)
	}
	if acme.Options.Headers["X-Test"] != "a//b" {
		t.Fatalf("header value mangled: %q", acme.Options.Headers["X-Test"])
	}
}

func TestParseConfigUnterminatedCommentDoesNotLeak(t *testing.T) {
	data := []byte(`{"provider":{"acme":{"options":{"apiKey":"sk-secret-in-comment"}}}} /* secret remains`)
	_, err := ParseConfigJSONC(data, "inline.jsonc")
	if err == nil {
		t.Fatal("ParseConfigJSONC() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "unterminated block comment") {
		t.Fatalf("error = %v, want unterminated comment", err)
	}
	if strings.Contains(err.Error(), "sk-secret-in-comment") {
		t.Fatalf("error leaked secret: %v", err)
	}
}

func TestLoadConfigFilesMerge(t *testing.T) {
	base := filepath.Join("testdata", "merge_base.json")
	over := filepath.Join("testdata", "merge_over.jsonc")
	cfg, err := LoadConfigFiles([]string{base, over})
	if err != nil {
		t.Fatalf("LoadConfigFiles: %v", err)
	}
	if cfg.Model != "new/model" || cfg.SmallModel != "new/small" {
		t.Fatalf("model fields = %q / %q", cfg.Model, cfg.SmallModel)
	}
	if !slices.Equal(cfg.Sources, []string{base, over}) {
		t.Fatalf("sources = %v", cfg.Sources)
	}
	acme := cfg.Providers["acme"]
	if acme.Name != "Project Acme" {
		t.Fatalf("name = %q", acme.Name)
	}
	if acme.Options.BaseURL != "https://project.test/v1" {
		t.Fatalf("baseURL = %q", acme.Options.BaseURL)
	}
	if acme.Options.APIKey != "sk-global-secret" {
		t.Fatalf("apiKey should survive from base layer: %q", acme.Options.APIKey)
	}
	if acme.Options.Headers["X-A"] != "1" || acme.Options.Headers["X-B"] != "2" ||
		acme.Options.Headers["X-Shared"] != "project" {
		t.Fatalf("merged headers = %v", acme.Options.Headers)
	}
	model := acme.Models["acme-large"]
	if model.Name != "Global Model" {
		t.Fatalf("model name = %q", model.Name)
	}
	if model.Limit == nil || model.Limit.Context != 99999 {
		t.Fatalf("model limit = %+v", model.Limit)
	}
	if model.Options["a"] != float64(1) || model.Options["b"] != float64(2) ||
		model.Options["shared"] != "project" {
		t.Fatalf("merged model options = %v", model.Options)
	}
}

func TestDiscoverAndLoadConfigFiles(t *testing.T) {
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
		`{"model":"global/model","provider":{"acme":{"name":"global"}}}`)
	write(filepath.Join(work, "opencode.json"),
		`{"model":"root-json/model","provider":{"acme":{"name":"root-json","options":{"headers":{"X-Step":"1"}}}}}`)
	write(filepath.Join(work, "opencode.jsonc"),
		`{"model":"root-jsonc/model","provider":{"acme":{"options":{"headers":{"X-Step":"2"}}}}}`)
	write(filepath.Join(work, ".opencode", "opencode.json"),
		`{"model":"dot-json/model","provider":{"acme":{"options":{"headers":{"X-Step":"3"}}}}}`)
	write(filepath.Join(work, ".opencode", "opencode.jsonc"),
		`{"model":"dot-jsonc/model","provider":{"acme":{"options":{"headers":{"X-Step":"4"}}}}} // last`)

	files := DiscoverConfigFiles(work, home)
	if len(files) != 5 {
		t.Fatalf("DiscoverConfigFiles = %v, want 5 files", files)
	}
	wantOrder := []string{
		filepath.Join(home, ".config", "opencode", "opencode.json"),
		filepath.Join(work, "opencode.json"),
		filepath.Join(work, "opencode.jsonc"),
		filepath.Join(work, ".opencode", "opencode.json"),
		filepath.Join(work, ".opencode", "opencode.jsonc"),
	}
	if !slices.Equal(files, wantOrder) {
		t.Fatalf("DiscoverConfigFiles order = %v, want %v", files, wantOrder)
	}
	cfg, err := LoadConfig(ConfigOptions{WorkDir: work, HomeDir: home})
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Model != "dot-jsonc/model" {
		t.Fatalf("model = %q, want last config to win", cfg.Model)
	}
	if cfg.Providers["acme"].Name != "root-json" {
		t.Fatalf("provider name = %q", cfg.Providers["acme"].Name)
	}
	if cfg.Providers["acme"].Options.Headers["X-Step"] != "4" {
		t.Fatalf("header X-Step = %q", cfg.Providers["acme"].Options.Headers["X-Step"])
	}
	if !slices.Equal(cfg.Sources, wantOrder) {
		t.Fatalf("cfg.Sources = %v", cfg.Sources)
	}
}

func TestLoadConfigMalformedDoesNotLeakSecret(t *testing.T) {
	path := filepath.Join("testdata", "malformed.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadConfigFiles([]string{path})
	if err == nil {
		t.Fatal("LoadConfigFiles() error = nil, want error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error does not name file: %v", err)
	}
	if !strings.Contains(err.Error(), "line") {
		t.Fatalf("error does not include line/column: %v", err)
	}
	if strings.Contains(err.Error(), "sk-super-secret-value") {
		t.Fatalf("error leaked secret: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, after) {
		t.Fatal("config loader modified its input file")
	}
}

func TestLoadConfigInvalidOptionErrorsSanitized(t *testing.T) {
	cases := map[string]string{
		"baseURL type": `{"provider":{"acme":{"options":{"baseURL":42}}}}`,
		"headers type": `{"provider":{"acme":{"options":{"headers":{"Authorization":["secret"]}}}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseConfigJSONC([]byte(body), "inline.json")
			if err == nil {
				t.Fatal("ParseConfigJSONC() error = nil, want error")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error leaked value: %v", err)
			}
		})
	}
}
