package opencodecompat

import (
	"fmt"
	"slices"
	"strings"
)

// ImportOptions configures one read-only import of OpenCode's catalog, config
// and credentials.
type ImportOptions struct {
	// Catalog overrides the embedded models.dev catalog. Nil uses
	// EmbeddedCatalog.
	Catalog *Catalog
	// WorkDir is the project directory searched for opencode.json[c] and
	// .opencode/opencode.json[c]. Empty defaults to the current directory.
	WorkDir string
	// HomeDir is searched for ~/.config/opencode/opencode.json[c] and
	// ~/.local/share/opencode/auth.json. Empty defaults to os.UserHomeDir.
	HomeDir string
	// ConfigPaths, when non-empty, replaces discovered config files.
	ConfigPaths []string
	// AuthPath, when non-empty, replaces the default auth source.
	AuthPath string
	// AuthContent, when non-empty, is parsed instead of reading auth files.
	AuthContent string
	// Getenv is used for OPENCODE_AUTH_CONTENT. Nil uses os.Getenv.
	Getenv func(string) string
}

// ProviderSpec is one provider San can register later. It is data only; the
// importer never touches San's global registry.
type ProviderSpec struct {
	ID         string
	Name       string
	Protocol   Protocol
	BaseURL    string
	EnvVars    []string
	Auth       Auth
	Headers    map[string]string
	Models     []CatalogModel
	ModelCount int
	NPM        string
	Doc        string
	Options    ProviderOptions
	// Source says whether the row came from "catalog", "config", or
	// "catalog+config".
	Source string
}

// Supported reports whether this provider resolves to a protocol San can
// register.
func (s ProviderSpec) Supported() bool { return s.Protocol.Supported() }

// Plan is the immutable result of an OpenCode import.
type Plan struct {
	Providers    []ProviderSpec
	DefaultModel string
	SmallModel   string
	ConfigFiles  []string
	AuthSource   string
}

// Provider finds a planned provider by ID.
func (p *Plan) Provider(id string) (*ProviderSpec, bool) {
	if p == nil {
		return nil, false
	}
	for i := range p.Providers {
		if p.Providers[i].ID == id {
			return &p.Providers[i], true
		}
	}
	return nil, false
}

// ProtocolCounts returns how many planned providers resolve to each protocol.
func (p *Plan) ProtocolCounts() map[Protocol]int {
	counts := map[Protocol]int{}
	if p == nil {
		return counts
	}
	for _, spec := range p.Providers {
		counts[spec.Protocol]++
	}
	return counts
}

// Import reads the embedded (or supplied) catalog, OpenCode config files and
// OpenCode auth.json, returning a plan without writing files or registering
// anything. Enabled/disabled provider lists filter the result; disabled wins
// over enabled when an ID appears in both.
func Import(opts ImportOptions) (*Plan, error) {
	catalog := opts.Catalog
	if catalog == nil {
		catalog = EmbeddedCatalog()
	}
	cfg, err := LoadConfig(ConfigOptions{
		WorkDir: opts.WorkDir,
		HomeDir: opts.HomeDir,
		Paths:   opts.ConfigPaths,
	})
	if err != nil {
		return nil, fmt.Errorf("opencodecompat: import: %w", err)
	}
	authStore, err := LoadAuth(AuthOptions{
		Path:    opts.AuthPath,
		HomeDir: opts.HomeDir,
		Content: opts.AuthContent,
		Getenv:  opts.Getenv,
	})
	if err != nil {
		return nil, fmt.Errorf("opencodecompat: import: %w", err)
	}
	if authStore == nil {
		authStore = &AuthStore{Entries: map[string]Auth{}}
	}

	idSet := map[string]bool{}
	for id := range catalog.Providers {
		idSet[id] = true
	}
	for id := range cfg.Providers {
		idSet[id] = true
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	plan := &Plan{
		DefaultModel: cfg.Model,
		SmallModel:   cfg.SmallModel,
		ConfigFiles:  slices.Clone(cfg.Sources),
		AuthSource:   authStore.Source,
	}
	for _, id := range ids {
		if !providerSelected(id, cfg) {
			continue
		}
		cp, inCatalog := catalog.Providers[id]
		pc, inConfig := cfg.Providers[id]
		if !inCatalog {
			cp = CatalogProvider{ID: id, Name: id}
		}
		var pcPtr *ProviderConfig
		if inConfig {
			pcCopy := pc
			pcPtr = &pcCopy
		}
		resolved := ResolveProvider(cp, pcPtr, authStore.AuthFor(id))
		models := mergeProviderModels(cp, pcPtr)
		resolved.ModelCount = len(models)

		source := "catalog"
		switch {
		case inCatalog && inConfig:
			source = "catalog+config"
		case !inCatalog && inConfig:
			source = "config"
		}
		spec := ProviderSpec{
			ID:         id,
			Name:       resolved.Name,
			Protocol:   resolved.Protocol,
			BaseURL:    resolved.BaseURL,
			EnvVars:    resolved.EnvVars,
			Auth:       resolved.Auth,
			Headers:    resolved.Headers,
			Models:     models,
			ModelCount: resolved.ModelCount,
			NPM:        resolved.NPM,
			Doc:        resolved.Doc,
			Source:     source,
		}
		if pcPtr != nil {
			spec.Options = pcPtr.Options
		}
		plan.Providers = append(plan.Providers, spec)
	}
	return plan, nil
}

func providerSelected(id string, cfg *Config) bool {
	if cfg == nil {
		return true
	}
	if slices.Contains(cfg.DisabledProviders, id) {
		return false
	}
	if len(cfg.EnabledProviders) > 0 && !slices.Contains(cfg.EnabledProviders, id) {
		return false
	}
	return true
}

func mergeProviderModels(cp CatalogProvider, pc *ProviderConfig) []CatalogModel {
	idSet := map[string]bool{}
	for id := range cp.Models {
		idSet[id] = true
	}
	if pc != nil {
		for id := range pc.Models {
			idSet[id] = true
		}
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]CatalogModel, 0, len(ids))
	for _, id := range ids {
		m, ok := cp.Models[id]
		if ok {
			m = m.clone()
		} else {
			m = CatalogModel{ID: id, Name: id}
		}
		m.ID = id
		if pc != nil {
			if mc, ok := pc.Models[id]; ok {
				applyModelConfig(&m, mc)
			}
		}
		if m.Name == "" {
			m.Name = m.ID
		}
		out = append(out, m)
	}
	return out
}

func applyModelConfig(m *CatalogModel, mc ModelConfig) {
	if mc.Name != "" {
		m.Name = mc.Name
	}
	if mc.Attachment != nil {
		m.Attachment = *mc.Attachment
	}
	if mc.Reasoning != nil {
		m.Reasoning = *mc.Reasoning
	}
	if mc.ToolCall != nil {
		m.ToolCall = *mc.ToolCall
	}
	if mc.Temperature != nil {
		m.Temperature = *mc.Temperature
	}
	if mc.Limit != nil {
		if mc.Limit.Context != 0 {
			m.Limit.Context = mc.Limit.Context
		}
		if mc.Limit.Output != 0 {
			m.Limit.Output = mc.Limit.Output
		}
	}
	if mc.Cost != nil {
		m.Cost = *mc.Cost
	}
	if mc.Modalities != nil {
		m.Modalities = Modalities{
			Input:  slices.Clone(mc.Modalities.Input),
			Output: slices.Clone(mc.Modalities.Output),
		}
	}
	if mc.Options != nil {
		if m.Options == nil {
			m.Options = map[string]any{}
		}
		deepMergeMap(m.Options, mc.Options)
	}
}

// Redacted returns a deep copy safe to log or display: credential values and
// sensitive header values are removed.
func (p *Plan) Redacted() *Plan {
	if p == nil {
		return nil
	}
	out := &Plan{
		Providers:    make([]ProviderSpec, len(p.Providers)),
		DefaultModel: p.DefaultModel,
		SmallModel:   p.SmallModel,
		ConfigFiles:  slices.Clone(p.ConfigFiles),
		AuthSource:   p.AuthSource,
	}
	for i, spec := range p.Providers {
		spec.Auth = spec.Auth.Redacted()
		spec.Headers = redactHeaders(spec.Headers)
		spec.EnvVars = slices.Clone(spec.EnvVars)
		spec.Options.APIKey = ""
		spec.Options.Headers = redactHeaders(spec.Options.Headers)
		spec.Options.Extra = redactExtra(spec.Options.Extra)
		models := make([]CatalogModel, len(spec.Models))
		for j, m := range spec.Models {
			clone := m.clone()
			clone.Options = redactExtra(m.Options)
			models[j] = clone
		}
		spec.Models = models
		out.Providers[i] = spec
	}
	return out
}

func redactExtra(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sensitiveOptionKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		switch x := v.(type) {
		case map[string]any:
			out[k] = redactExtra(x)
		case string:
			out[k] = x
		default:
			out[k] = cloneAnyValue(x)
		}
	}
	return out
}

func sensitiveOptionKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "apikey", "api_key", "authorization", "token", "access_token", "refresh_token",
		"secret", "client_secret", "password", "cookie", "set-cookie", "accountid", "account_id":
		return true
	}
	return strings.Contains(lower, "authorization") && strings.Contains(lower, "header")
}
