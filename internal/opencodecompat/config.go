package opencodecompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// OpenCode configuration file names, in load order. Global files under
// ~/.config/opencode load first, then project files; later files override
// earlier ones field by field.
const (
	ConfigFileName      = "opencode.json"
	ConfigJSONCFileName = "opencode.jsonc"
)

var projectConfigFiles = []string{
	ConfigFileName,
	ConfigJSONCFileName,
	filepath.Join(".opencode", ConfigFileName),
	filepath.Join(".opencode", ConfigJSONCFileName),
}

// Config is the merged, read-only projection of OpenCode configuration files.
type Config struct {
	Providers         map[string]ProviderConfig `json:"provider,omitempty"`
	EnabledProviders  []string                  `json:"enabled_providers,omitempty"`
	DisabledProviders []string                  `json:"disabled_providers,omitempty"`
	Model             string                    `json:"model,omitempty"`
	SmallModel        string                    `json:"small_model,omitempty"`
	Sources           []string                  `json:"-"`
}

// ProviderConfig is one OpenCode provider entry, including custom providers.
type ProviderConfig struct {
	ID        string                 `json:"id,omitempty"`
	Name      string                 `json:"name,omitempty"`
	NPM       string                 `json:"npm,omitempty"`
	API       string                 `json:"api,omitempty"`
	Env       []string               `json:"env,omitempty"`
	Doc       string                 `json:"doc,omitempty"`
	Options   ProviderOptions        `json:"options,omitempty"`
	Models    map[string]ModelConfig `json:"models,omitempty"`
	Whitelist []string               `json:"whitelist,omitempty"`
	Blacklist []string               `json:"blacklist,omitempty"`
}

// ProviderOptions holds the provider options San understands plus every other
// option verbatim in Extra. APIKey is a secret and is never included in error
// messages or redacted plans.
type ProviderOptions struct {
	BaseURL string
	APIKey  string
	Headers map[string]string
	Extra   map[string]any
}

// ModelConfig is one OpenCode model override or custom model entry.
type ModelConfig struct {
	ID          string
	Name        string
	Attachment  *bool
	Reasoning   *bool
	ToolCall    *bool
	Temperature *bool
	Limit       *Limit
	Cost        *Cost
	Modalities  *Modalities
	Options     map[string]any
}

// ConfigOptions selects which OpenCode configuration files to read. Paths, when
// non-empty, replaces discovery with the exact files listed. Discovery reads
// global files under HomeDir then project files under WorkDir.
type ConfigOptions struct {
	WorkDir string
	HomeDir string
	Paths   []string
}

// DiscoverConfigFiles returns existing OpenCode config files in load order:
// global ~/.config/opencode/opencode.json[c], then opencode.json[c] and
// .opencode/opencode.json[c] under workDir.
func DiscoverConfigFiles(workDir, homeDir string) []string {
	var candidates []string
	if homeDir != "" {
		candidates = append(candidates,
			filepath.Join(homeDir, ".config", "opencode", ConfigFileName),
			filepath.Join(homeDir, ".config", "opencode", ConfigJSONCFileName),
		)
	}
	if workDir != "" {
		for _, name := range projectConfigFiles {
			candidates = append(candidates, filepath.Join(workDir, name))
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		key, err := filepath.Abs(path)
		if err != nil {
			key = filepath.Clean(path)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, path)
	}
	return out
}

// LoadConfig discovers and merges OpenCode configuration. Missing files are
// ignored during discovery; malformed files are errors.
func LoadConfig(opts ConfigOptions) (*Config, error) {
	paths := slices.Clone(opts.Paths)
	if len(paths) == 0 {
		workDir := opts.WorkDir
		if workDir == "" {
			if wd, err := os.Getwd(); err == nil {
				workDir = wd
			}
		}
		homeDir := opts.HomeDir
		if homeDir == "" {
			if home, err := os.UserHomeDir(); err == nil {
				homeDir = home
			}
		}
		paths = DiscoverConfigFiles(workDir, homeDir)
	}
	return LoadConfigFiles(paths)
}

// LoadConfigFiles parses and merges the named OpenCode config files in order.
// Each path must exist; a malformed or unreadable file fails the whole load
// without echoing file contents or option values.
func LoadConfigFiles(paths []string) (*Config, error) {
	merged := &mergedRaw{providers: map[string]*rawProvider{}}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("opencodecompat: reading config %s: %w", path, err)
		}
		raw, err := parseRawConfig(data)
		if err != nil {
			return nil, fmt.Errorf("opencodecompat: config %s: %w", path, err)
		}
		merged.merge(raw)
	}
	out, err := merged.config()
	if err != nil {
		return nil, err
	}
	out.Sources = slices.Clone(paths)
	return out, nil
}

// ParseConfigJSONC parses one OpenCode JSON or JSONC document. source is used
// only in error messages.
func ParseConfigJSONC(data []byte, source string) (*Config, error) {
	raw, err := parseRawConfig(data)
	if err != nil {
		if source != "" {
			return nil, fmt.Errorf("opencodecompat: config %s: %w", source, err)
		}
		return nil, fmt.Errorf("opencodecompat: config: %w", err)
	}
	merged := &mergedRaw{providers: map[string]*rawProvider{}}
	merged.merge(raw)
	out, err := merged.config()
	if err != nil {
		return nil, err
	}
	if source != "" {
		out.Sources = []string{source}
	}
	return out, nil
}

// --- raw shape and merge ---------------------------------------------------

type rawConfig struct {
	Providers         map[string]rawProvider `json:"provider"`
	EnabledProviders  *[]string              `json:"enabled_providers"`
	DisabledProviders *[]string              `json:"disabled_providers"`
	Model             *string                `json:"model"`
	SmallModel        *string                `json:"small_model"`
}

type rawProvider struct {
	ID        *string             `json:"id"`
	Name      *string             `json:"name"`
	NPM       *string             `json:"npm"`
	API       *string             `json:"api"`
	Env       *[]string           `json:"env"`
	Doc       *string             `json:"doc"`
	Options   map[string]any      `json:"options"`
	Models    map[string]rawModel `json:"models"`
	Whitelist *[]string           `json:"whitelist"`
	Blacklist *[]string           `json:"blacklist"`
}

type rawModel struct {
	ID          *string        `json:"id"`
	Name        *string        `json:"name"`
	Attachment  *bool          `json:"attachment"`
	Reasoning   *bool          `json:"reasoning"`
	ToolCall    *bool          `json:"tool_call"`
	Temperature *bool          `json:"temperature"`
	Limit       *rawLimit      `json:"limit"`
	Cost        *rawCost       `json:"cost"`
	Modalities  *Modalities    `json:"modalities"`
	Options     map[string]any `json:"options"`
}

type rawLimit struct {
	Context *int `json:"context"`
	Output  *int `json:"output"`
}

type rawCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

func parseRawConfig(data []byte) (*rawConfig, error) {
	normalized, err := normalizeJSONC(data)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(normalized)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("config is empty")
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("config must be a JSON object")
	}
	var raw rawConfig
	if err := json.Unmarshal(normalized, &raw); err != nil {
		return nil, formatJSONError(err, normalized)
	}
	return &raw, nil
}

func formatJSONError(err error, data []byte) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		line, col := offsetLineCol(data, syntax.Offset)
		return fmt.Errorf("invalid JSON at line %d, column %d", line, col)
	}
	// Type errors mention field and Go type names only, never values.
	return fmt.Errorf("invalid config: %w", err)
}

func offsetLineCol(data []byte, offset int64) (int, int) {
	if offset < 1 {
		return 1, 1
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	line, col := 1, 1
	for _, b := range data[:offset-1] {
		if b == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// normalizeJSONC strips // and /* */ comments and trailing commas while
// preserving line breaks so syntax errors still point at the original place.
func normalizeJSONC(data []byte) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	out := make([]byte, 0, len(data))
	line, col := 1, 1
	inString, escaped := false, false
	for i := 0; i < len(data); {
		c := data[i]
		if inString {
			out = append(out, c)
			if c == '\n' {
				line++
				col = 1
			} else {
				col++
			}
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			i++
			continue
		}
		switch {
		case c == '"':
			inString = true
			out = append(out, c)
			col++
			i++
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			i += 2
			col += 2
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				out = append(out, ' ')
				i++
				col++
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			startLine, startCol := line, col
			i += 2
			col += 2
			closed := false
			for i < len(data) {
				if data[i] == '*' && i+1 < len(data) && data[i+1] == '/' {
					i += 2
					col += 2
					closed = true
					break
				}
				if data[i] == '\n' {
					out = append(out, '\n')
					line++
					col = 1
					i++
					continue
				}
				if data[i] == '\r' {
					out = append(out, '\r')
					i++
					continue
				}
				out = append(out, ' ')
				col++
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated block comment at line %d, column %d", startLine, startCol)
			}
		default:
			out = append(out, c)
			if c == '\n' {
				line++
				col = 1
			} else {
				col++
			}
			i++
		}
	}
	return removeTrailingCommas(out), nil
}

func removeTrailingCommas(data []byte) []byte {
	out := slices.Clone(data)
	inString, escaped := false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c != ',' {
			continue
		}
		j := i + 1
		for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
			j++
		}
		if j < len(out) && (out[j] == '}' || out[j] == ']') {
			out[i] = ' '
		}
	}
	return out
}

type mergedRaw struct {
	providers map[string]*rawProvider
	enabled   *[]string
	disabled  *[]string
	model     *string
	small     *string
}

func (m *mergedRaw) merge(top *rawConfig) {
	if top == nil {
		return
	}
	for id, row := range top.Providers {
		cur := m.providers[id]
		if cur == nil {
			cur = &rawProvider{}
			m.providers[id] = cur
		}
		mergeRawProvider(cur, &row)
	}
	if top.EnabledProviders != nil {
		v := slices.Clone(*top.EnabledProviders)
		m.enabled = &v
	}
	if top.DisabledProviders != nil {
		v := slices.Clone(*top.DisabledProviders)
		m.disabled = &v
	}
	if top.Model != nil {
		v := *top.Model
		m.model = &v
	}
	if top.SmallModel != nil {
		v := *top.SmallModel
		m.small = &v
	}
}

func mergeRawProvider(dst, src *rawProvider) {
	if src.ID != nil {
		v := *src.ID
		dst.ID = &v
	}
	if src.Name != nil {
		v := *src.Name
		dst.Name = &v
	}
	if src.NPM != nil {
		v := *src.NPM
		dst.NPM = &v
	}
	if src.API != nil {
		v := *src.API
		dst.API = &v
	}
	if src.Env != nil {
		v := slices.Clone(*src.Env)
		dst.Env = &v
	}
	if src.Doc != nil {
		v := *src.Doc
		dst.Doc = &v
	}
	if src.Options != nil {
		if dst.Options == nil {
			dst.Options = map[string]any{}
		}
		deepMergeMap(dst.Options, src.Options)
	}
	if src.Whitelist != nil {
		v := slices.Clone(*src.Whitelist)
		dst.Whitelist = &v
	}
	if src.Blacklist != nil {
		v := slices.Clone(*src.Blacklist)
		dst.Blacklist = &v
	}
	if len(src.Models) > 0 {
		if dst.Models == nil {
			dst.Models = make(map[string]rawModel, len(src.Models))
		}
		for id, model := range src.Models {
			cur, ok := dst.Models[id]
			if !ok {
				cur = rawModel{}
			}
			mergeRawModel(&cur, &model)
			dst.Models[id] = cur
		}
	}
}

func mergeRawModel(dst, src *rawModel) {
	if src.ID != nil {
		v := *src.ID
		dst.ID = &v
	}
	if src.Name != nil {
		v := *src.Name
		dst.Name = &v
	}
	if src.Attachment != nil {
		v := *src.Attachment
		dst.Attachment = &v
	}
	if src.Reasoning != nil {
		v := *src.Reasoning
		dst.Reasoning = &v
	}
	if src.ToolCall != nil {
		v := *src.ToolCall
		dst.ToolCall = &v
	}
	if src.Temperature != nil {
		v := *src.Temperature
		dst.Temperature = &v
	}
	if src.Limit != nil {
		if dst.Limit == nil {
			dst.Limit = &rawLimit{}
		}
		if src.Limit.Context != nil {
			v := *src.Limit.Context
			dst.Limit.Context = &v
		}
		if src.Limit.Output != nil {
			v := *src.Limit.Output
			dst.Limit.Output = &v
		}
	}
	if src.Cost != nil {
		if dst.Cost == nil {
			dst.Cost = &rawCost{}
		}
		if src.Cost.Input != nil {
			v := *src.Cost.Input
			dst.Cost.Input = &v
		}
		if src.Cost.Output != nil {
			v := *src.Cost.Output
			dst.Cost.Output = &v
		}
		if src.Cost.CacheRead != nil {
			v := *src.Cost.CacheRead
			dst.Cost.CacheRead = &v
		}
		if src.Cost.CacheWrite != nil {
			v := *src.Cost.CacheWrite
			dst.Cost.CacheWrite = &v
		}
	}
	if src.Modalities != nil {
		v := Modalities{
			Input:  slices.Clone(src.Modalities.Input),
			Output: slices.Clone(src.Modalities.Output),
		}
		dst.Modalities = &v
	}
	if src.Options != nil {
		if dst.Options == nil {
			dst.Options = map[string]any{}
		}
		deepMergeMap(dst.Options, src.Options)
	}
}

func deepMergeMap(dst, src map[string]any) {
	for k, v := range src {
		sv, ok := v.(map[string]any)
		if ok {
			if existing, ok := dst[k].(map[string]any); ok {
				deepMergeMap(existing, sv)
				continue
			}
			clone := map[string]any{}
			deepMergeMap(clone, sv)
			dst[k] = clone
			continue
		}
		dst[k] = cloneAnyValue(v)
	}
}

func (m *mergedRaw) config() (*Config, error) {
	out := &Config{Providers: make(map[string]ProviderConfig, len(m.providers))}
	if m.enabled != nil {
		out.EnabledProviders = slices.Clone(*m.enabled)
	}
	if m.disabled != nil {
		out.DisabledProviders = slices.Clone(*m.disabled)
	}
	if m.model != nil {
		out.Model = *m.model
	}
	if m.small != nil {
		out.SmallModel = *m.small
	}
	ids := make([]string, 0, len(m.providers))
	for id := range m.providers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		raw := m.providers[id]
		p := ProviderConfig{ID: id}
		if raw.ID != nil && *raw.ID != "" {
			p.ID = *raw.ID
		}
		if raw.Name != nil {
			p.Name = *raw.Name
		}
		if raw.NPM != nil {
			p.NPM = *raw.NPM
		}
		if raw.API != nil {
			p.API = *raw.API
		}
		if raw.Env != nil {
			p.Env = slices.Clone(*raw.Env)
		}
		if raw.Doc != nil {
			p.Doc = *raw.Doc
		}
		if raw.Whitelist != nil {
			p.Whitelist = slices.Clone(*raw.Whitelist)
		}
		if raw.Blacklist != nil {
			p.Blacklist = slices.Clone(*raw.Blacklist)
		}
		opts, err := convertProviderOptions(raw.Options, id)
		if err != nil {
			return nil, err
		}
		p.Options = opts
		if len(raw.Models) > 0 {
			p.Models = make(map[string]ModelConfig, len(raw.Models))
			modelIDs := make([]string, 0, len(raw.Models))
			for modelID := range raw.Models {
				modelIDs = append(modelIDs, modelID)
			}
			slices.Sort(modelIDs)
			for _, modelID := range modelIDs {
				rm := raw.Models[modelID]
				mc := ModelConfig{
					ID:          modelID,
					Attachment:  cloneBool(rm.Attachment),
					Reasoning:   cloneBool(rm.Reasoning),
					ToolCall:    cloneBool(rm.ToolCall),
					Temperature: cloneBool(rm.Temperature),
					Options:     cloneAnyMap(rm.Options),
				}
				if rm.ID != nil && *rm.ID != "" {
					mc.ID = *rm.ID
				}
				if rm.Name != nil {
					mc.Name = *rm.Name
				}
				if rm.Limit != nil {
					mc.Limit = &Limit{}
					if rm.Limit.Context != nil {
						mc.Limit.Context = *rm.Limit.Context
					}
					if rm.Limit.Output != nil {
						mc.Limit.Output = *rm.Limit.Output
					}
				}
				if rm.Cost != nil {
					mc.Cost = &Cost{}
					if rm.Cost.Input != nil {
						mc.Cost.Input = *rm.Cost.Input
					}
					if rm.Cost.Output != nil {
						mc.Cost.Output = *rm.Cost.Output
					}
					if rm.Cost.CacheRead != nil {
						mc.Cost.CacheRead = *rm.Cost.CacheRead
					}
					if rm.Cost.CacheWrite != nil {
						mc.Cost.CacheWrite = *rm.Cost.CacheWrite
					}
				}
				if rm.Modalities != nil {
					mc.Modalities = &Modalities{
						Input:  slices.Clone(rm.Modalities.Input),
						Output: slices.Clone(rm.Modalities.Output),
					}
				}
				p.Models[modelID] = mc
			}
		}
		out.Providers[id] = p
	}
	return out, nil
}

func cloneBool(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func convertProviderOptions(raw map[string]any, providerID string) (ProviderOptions, error) {
	var out ProviderOptions
	if raw == nil {
		return out, nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := raw[k]
		switch k {
		case "baseURL":
			s, ok := v.(string)
			if !ok {
				return out, fmt.Errorf("opencodecompat: provider %q: options.baseURL must be a string", providerID)
			}
			out.BaseURL = s
		case "apiKey":
			s, ok := v.(string)
			if !ok {
				return out, fmt.Errorf("opencodecompat: provider %q: options.apiKey must be a string", providerID)
			}
			out.APIKey = s
		case "headers":
			headers, ok := v.(map[string]any)
			if !ok {
				return out, fmt.Errorf("opencodecompat: provider %q: options.headers must be an object", providerID)
			}
			out.Headers = make(map[string]string, len(headers))
			headerNames := make([]string, 0, len(headers))
			for hk := range headers {
				headerNames = append(headerNames, hk)
			}
			slices.Sort(headerNames)
			for _, hk := range headerNames {
				hs, ok := headers[hk].(string)
				if !ok {
					return out, fmt.Errorf("opencodecompat: provider %q: options.headers[%q] must be a string", providerID, hk)
				}
				out.Headers[hk] = hs
			}
		default:
			if out.Extra == nil {
				out.Extra = map[string]any{}
			}
			out.Extra[k] = cloneAnyValue(v)
		}
	}
	return out, nil
}
