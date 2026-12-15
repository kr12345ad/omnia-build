package opencodecompat

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sync"
)

// The package embeds the full models.dev provider catalog (the same universe
// OpenCode reads): provider metadata, npm packages, base URLs, and every
// model's limits, pricing, modalities and capabilities. San's own
// internal/llm/data/models.dev.json is trimmed to San's vendors and model
// fields only, so it cannot resolve the 330-provider OpenCode catalog; the
// loader still accepts that trimmed shape when a caller supplies it.
//
//go:embed data/models.dev.json.gz
var embeddedCatalogFS embed.FS

const maxCatalogBytes = 64 << 20

// Catalog is the parsed models.dev universe, keyed by provider ID.
type Catalog struct {
	Providers map[string]CatalogProvider `json:"providers"`
}

// CatalogProvider is one models.dev provider row.
type CatalogProvider struct {
	ID     string                  `json:"id,omitempty"`
	Name   string                  `json:"name,omitempty"`
	NPM    string                  `json:"npm,omitempty"`
	API    string                  `json:"api,omitempty"`
	Env    []string                `json:"env,omitempty"`
	Doc    string                  `json:"doc,omitempty"`
	Models map[string]CatalogModel `json:"models,omitempty"`
}

// CatalogModel is one models.dev model row.
type CatalogModel struct {
	ID               string            `json:"id,omitempty"`
	Name             string            `json:"name,omitempty"`
	Description      string            `json:"description,omitempty"`
	Family           string            `json:"family,omitempty"`
	ReleaseDate      string            `json:"release_date,omitempty"`
	LastUpdated      string            `json:"last_updated,omitempty"`
	Attachment       bool              `json:"attachment,omitempty"`
	ToolCall         bool              `json:"tool_call,omitempty"`
	Reasoning        bool              `json:"reasoning,omitempty"`
	Temperature      bool              `json:"temperature,omitempty"`
	OpenWeights      bool              `json:"open_weights,omitempty"`
	Status           string            `json:"status,omitempty"`
	Modalities       Modalities        `json:"modalities,omitempty"`
	Limit            Limit             `json:"limit,omitempty"`
	Cost             Cost              `json:"cost,omitempty"`
	ReasoningOptions []ReasoningOption `json:"reasoning_options,omitempty"`

	// Options records OpenCode model options when a model is merged into a
	// Plan; it is absent from raw models.dev rows.
	Options map[string]any `json:"options,omitempty"`
}

// Modalities lists accepted input and produced output kinds.
type Modalities struct {
	Input  []string `json:"input,omitempty"`
	Output []string `json:"output,omitempty"`
}

// Limit is a model's token limits.
type Limit struct {
	Context int `json:"context,omitempty"`
	Output  int `json:"output,omitempty"`
}

// Cost is a model's published rate card in USD per million tokens.
type Cost struct {
	Input      float64 `json:"input,omitempty"`
	Output     float64 `json:"output,omitempty"`
	CacheRead  float64 `json:"cache_read,omitempty"`
	CacheWrite float64 `json:"cache_write,omitempty"`
}

// ReasoningOption is one way a model's reasoning can be selected.
type ReasoningOption struct {
	Type   string   `json:"type,omitempty"`
	Values []string `json:"values,omitempty"`
}

// EmbeddedCatalog returns a fresh copy of the full models.dev catalog embedded
// with this package. A corrupt embedded file is a build defect, so it panics
// rather than returning an error callers cannot act on.
func EmbeddedCatalog() *Catalog {
	c, err := embeddedCatalog()
	if err != nil {
		panic(fmt.Sprintf("opencodecompat: embedded models.dev catalog: %v", err))
	}
	return c.Clone()
}

var embeddedCatalog = sync.OnceValues(func() (*Catalog, error) {
	raw, err := embeddedCatalogFS.ReadFile("data/models.dev.json.gz")
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return LoadCatalog(io.LimitReader(zr, maxCatalogBytes))
})

// LoadCatalog parses a models.dev JSON document from r. It accepts both the
// full models.dev shape and San's trimmed vendor->{models} shape.
func LoadCatalog(r io.Reader) (*Catalog, error) {
	if r == nil {
		return nil, fmt.Errorf("opencodecompat: nil catalog reader")
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxCatalogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("opencodecompat: reading catalog: %w", err)
	}
	if len(raw) > maxCatalogBytes {
		return nil, fmt.Errorf("opencodecompat: catalog exceeds %d bytes", maxCatalogBytes)
	}
	return ParseCatalog(raw)
}

// ParseCatalog parses a models.dev JSON document already in memory.
func ParseCatalog(data []byte) (*Catalog, error) {
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("opencodecompat: parsing catalog: %w", err)
	}
	if rows == nil {
		return nil, fmt.Errorf("opencodecompat: catalog must be a JSON object")
	}
	out := &Catalog{Providers: make(map[string]CatalogProvider, len(rows))}
	ids := slices.Sorted(maps.Keys(rows))
	for _, key := range ids {
		var p CatalogProvider
		if err := json.Unmarshal(rows[key], &p); err != nil {
			return nil, fmt.Errorf("opencodecompat: provider %q: %w", key, err)
		}
		if p.ID == "" {
			p.ID = key
		}
		if len(p.Models) > 0 {
			models := make(map[string]CatalogModel, len(p.Models))
			for modelKey, model := range p.Models {
				if model.ID == "" {
					model.ID = modelKey
				}
				if model.Name == "" {
					model.Name = model.ID
				}
				models[modelKey] = model
			}
			p.Models = models
		}
		out.Providers[key] = p
	}
	return out, nil
}

// LoadCatalogFile reads and parses a models.dev JSON file.
func LoadCatalogFile(path string) (*Catalog, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opencodecompat: opening catalog: %w", err)
	}
	defer f.Close()
	c, err := LoadCatalog(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Clone returns a deep copy so callers cannot mutate a cached catalog.
func (c *Catalog) Clone() *Catalog {
	if c == nil {
		return &Catalog{Providers: map[string]CatalogProvider{}}
	}
	out := &Catalog{Providers: make(map[string]CatalogProvider, len(c.Providers))}
	for id, p := range c.Providers {
		out.Providers[id] = p.clone()
	}
	return out
}

func (p CatalogProvider) clone() CatalogProvider {
	out := p
	out.Env = slices.Clone(p.Env)
	if p.Models != nil {
		out.Models = make(map[string]CatalogModel, len(p.Models))
		for id, m := range p.Models {
			out.Models[id] = m.clone()
		}
	}
	return out
}

func (m CatalogModel) clone() CatalogModel {
	out := m
	out.Modalities.Input = slices.Clone(m.Modalities.Input)
	out.Modalities.Output = slices.Clone(m.Modalities.Output)
	if m.ReasoningOptions != nil {
		out.ReasoningOptions = make([]ReasoningOption, len(m.ReasoningOptions))
		for i, opt := range m.ReasoningOptions {
			out.ReasoningOptions[i] = ReasoningOption{Type: opt.Type, Values: slices.Clone(opt.Values)}
		}
	}
	out.Options = cloneAnyMap(m.Options)
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneAnyMap(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneAnyValue(item)
		}
		return out
	default:
		return v
	}
}

// Provider returns a provider row by ID.
func (c *Catalog) Provider(id string) (CatalogProvider, bool) {
	if c == nil {
		return CatalogProvider{}, false
	}
	p, ok := c.Providers[id]
	return p, ok
}

// IDs returns every provider ID in sorted order.
func (c *Catalog) IDs() []string {
	if c == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(c.Providers))
}

// ProviderCount returns the number of providers in the catalog.
func (c *Catalog) ProviderCount() int {
	if c == nil {
		return 0
	}
	return len(c.Providers)
}

// ModelCount returns the number of catalog models across all providers.
func (c *Catalog) ModelCount() int {
	if c == nil {
		return 0
	}
	total := 0
	for _, p := range c.Providers {
		total += len(p.Models)
	}
	return total
}

// ProtocolCounts returns how many providers resolve to each protocol.
func (c *Catalog) ProtocolCounts() map[Protocol]int {
	counts := map[Protocol]int{}
	if c == nil {
		return counts
	}
	for _, p := range c.Providers {
		counts[ResolveProvider(p, nil, Auth{}).Protocol]++
	}
	return counts
}

// ResolveProvider looks up a catalog provider and resolves it with no config
// or auth overrides.
func (c *Catalog) ResolveProvider(id string, cfg *ProviderConfig, auth Auth) (ResolvedProvider, bool) {
	p, ok := c.Provider(id)
	if !ok {
		return ResolvedProvider{}, false
	}
	return ResolveProvider(p, cfg, auth), true
}
