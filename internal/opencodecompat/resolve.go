package opencodecompat

import (
	"maps"
	"slices"
	"strings"
)

// ResolvedProvider is one provider after catalog metadata is combined with
// OpenCode config and auth overrides.
type ResolvedProvider struct {
	ID         string
	Name       string
	Protocol   Protocol
	BaseURL    string
	EnvVars    []string
	Auth       Auth
	Headers    map[string]string
	ModelCount int
	NPM        string
	Doc        string
}

// ResolveProvider resolves one provider's protocol, endpoint, environment,
// auth, headers and model count. cfg and auth may be zero values.
//
// Precedence: config baseURL/API overrides the catalog API; config npm
// overrides the catalog npm; config env overrides catalog env; config headers
// are copied verbatim; auth wins over options.apiKey, which becomes an API-key
// Auth when auth is absent.
func ResolveProvider(p CatalogProvider, cfg *ProviderConfig, auth Auth) ResolvedProvider {
	id := strings.TrimSpace(p.ID)
	if id == "" && cfg != nil {
		id = strings.TrimSpace(cfg.ID)
	}
	npm := strings.TrimSpace(p.NPM)
	if cfg != nil && strings.TrimSpace(cfg.NPM) != "" {
		npm = strings.TrimSpace(cfg.NPM)
	}
	baseURL := strings.TrimSpace(p.API)
	if cfg != nil {
		if v := strings.TrimSpace(cfg.Options.BaseURL); v != "" {
			baseURL = v
		} else if v := strings.TrimSpace(cfg.API); v != "" {
			baseURL = v
		}
	}
	protocol := resolveProtocolFor(id, npm, baseURL)

	name := strings.TrimSpace(p.Name)
	if cfg != nil && strings.TrimSpace(cfg.Name) != "" {
		name = strings.TrimSpace(cfg.Name)
	}
	if name == "" {
		name = id
	}

	env := slices.Clone(p.Env)
	if cfg != nil && len(cfg.Env) > 0 {
		env = slices.Clone(cfg.Env)
	}
	if env == nil {
		env = []string{}
	}

	var headers map[string]string
	if cfg != nil && len(cfg.Options.Headers) > 0 {
		headers = maps.Clone(cfg.Options.Headers)
	}

	if !auth.Present() && cfg != nil && cfg.Options.APIKey != "" {
		auth = Auth{Type: AuthTypeAPI, Key: cfg.Options.APIKey}
	}

	modelCount := len(p.Models)
	if cfg != nil {
		for modelID := range cfg.Models {
			if _, exists := p.Models[modelID]; !exists {
				modelCount++
			}
		}
	}

	doc := p.Doc
	if cfg != nil && cfg.Doc != "" {
		doc = cfg.Doc
	}

	return ResolvedProvider{
		ID:         id,
		Name:       name,
		Protocol:   protocol,
		BaseURL:    baseURL,
		EnvVars:    env,
		Auth:       auth,
		Headers:    headers,
		ModelCount: modelCount,
		NPM:        npm,
		Doc:        doc,
	}
}

// Supported reports whether this provider resolves to a protocol San can
// register.
func (r ResolvedProvider) Supported() bool { return r.Protocol.Supported() }

// Redacted returns a copy with credentials and sensitive header values
// removed.
func (r ResolvedProvider) Redacted() ResolvedProvider {
	r.Auth = r.Auth.Redacted()
	r.Headers = redactHeaders(r.Headers)
	return r
}

func redactHeaders(headers map[string]string) map[string]string {
	if headers == nil {
		return nil
	}
	out := make(map[string]string, len(headers))
	for name, value := range headers {
		if sensitiveHeader(name) {
			out[name] = "[REDACTED]"
		} else {
			out[name] = value
		}
	}
	return out
}

func sensitiveHeader(name string) bool {
	lower := strings.ToLower(name)
	for _, part := range []string{"authorization", "api-key", "apikey", "token", "secret", "cookie", "password"} {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}
