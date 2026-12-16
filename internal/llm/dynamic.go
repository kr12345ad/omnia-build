package llm

import (
	"context"
	"fmt"
	"strings"

	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/catalog"
	"github.com/genai-io/sdk-go/pkg/ai/endpoint"

	"github.com/genai-io/san/internal/infra/secret"
)

// DynamicSpec describes a provider that is not in the SDK's catalog: an
// OpenCode catalog row, a user-defined endpoint, or a provider a plugin
// supplied. San's built-in vendors stay in vendor_table.go; this is the seam
// for everything discovered at runtime.
type DynamicSpec struct {
	// ID is the lowercase provider key. It is also the key the picker stores.
	ID string
	// Name is the provider-level display name.
	Name string
	// Protocol is the wire shape the endpoint speaks.
	Protocol ai.API
	// BaseURL is the endpoint. Empty uses the protocol driver's default.
	BaseURL string
	// APIKey is an already-resolved credential. Prefer EnvVars for values the
	// user can rotate outside San; this field is for imported credentials.
	APIKey string
	// EnvVars are read through the secret store, in order. The first non-empty
	// value is the credential.
	EnvVars []string
	// Headers are sent on every request.
	Headers map[string]string
	// SessionHeaders, when non-nil, returns headers derived from the active
	// conversation ID and layered over Headers for cached request routing.
	SessionHeaders func(sessionID string) map[string]string
	// Models is the static baseline advertised by the provider. It may be
	// empty when the endpoint publishes its own listing.
	Models []ai.Model
	// Compat is the protocol behavior copied onto models that do not state
	// their own.
	Compat any
	// Order places the provider in the picker. Zero sorts after the built-ins.
	Order int
}

// RegisterDynamic adds one runtime-discovered provider. It is safe to call
// after Initialize; the registry is the same one the built-in table fills.
//
// The caller owns the decision to import credentials. This function never
// writes the secret store; EnvVars are only read when a connection is opened.
func RegisterDynamic(spec DynamicSpec) error {
	id := ProviderID(strings.ToLower(strings.TrimSpace(spec.ID)))
	if id == "" {
		return fmt.Errorf("llm: dynamic provider has no ID")
	}
	if spec.Name == "" {
		spec.Name = string(id)
	}
	if spec.Protocol == "" {
		spec.Protocol = ai.APIOpenAIChat
	}
	if spec.Protocol == ai.APIOpenAIChat && spec.BaseURL == "" && spec.APIKey == "" && len(spec.EnvVars) == 0 {
		return fmt.Errorf("llm: dynamic provider %q has no endpoint or credential", id)
	}
	if _, exists := GetMeta(id, AuthAPIKey); exists {
		return fmt.Errorf("llm: provider %q is already registered", id)
	}

	vendor := catalog.Vendor{
		ID:          string(id),
		DisplayName: spec.Name,
		API:         spec.Protocol,
		BaseURL:     spec.BaseURL,
		KeyEnv:      append([]string(nil), spec.EnvVars...),
		Compat:      spec.Compat,
		Headers:     copyHeaders(spec.Headers),
	}
	models := append([]ai.Model(nil), spec.Models...)
	meta := Meta{
		Provider:    id,
		AuthMethod:  AuthAPIKey,
		EnvVars:     append([]string(nil), spec.EnvVars...),
		DisplayName: "Direct API",
		Ready: func() bool {
			if strings.TrimSpace(spec.APIKey) != "" {
				return true
			}
			for _, name := range spec.EnvVars {
				if strings.TrimSpace(secret.Resolve(name)) != "" {
					return true
				}
			}
			return false
		},
	}

	factory := func(ctx context.Context) (Provider, error) {
		key := strings.TrimSpace(spec.APIKey)
		if key == "" {
			for _, name := range spec.EnvVars {
				if value := strings.TrimSpace(secret.Resolve(name)); value != "" {
					key = value
					break
				}
			}
		}
		cfg := endpoint.Config{
			APIKey:  key,
			BaseURL: spec.BaseURL,
			Headers: copyHeaders(spec.Headers),
			Models:  append([]ai.Model(nil), models...),
		}
		provider := newVendorProvider(providerName(meta), vendor, cfg)
		provider.sessionHeaders = spec.SessionHeaders
		return provider, nil
	}

	Register(meta, factory)
	RegisterProviderDisplay(id, ProviderDisplay{Name: spec.Name, Order: spec.Order})
	if len(models) > 0 {
		RegisterCostEstimator(id, AuthAPIKey, dynamicCostEstimator(models))
	}
	return nil
}

func copyHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func dynamicCostEstimator(models []ai.Model) CostEstimator {
	byID := make(map[string]ai.Model, len(models))
	for _, model := range models {
		byID[strings.ToLower(model.ID)] = model
	}
	return func(modelID string, usage Usage) (Money, bool) {
		model, ok := byID[strings.ToLower(modelID)]
		if !ok || !model.Pricing.Known() {
			return Money{}, false
		}
		cost := model.Pricing.Cost(usage)
		return Money{Amount: cost.Total, Currency: Currency(cost.Currency)}, true
	}
}
