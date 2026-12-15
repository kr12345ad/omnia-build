package opencodecompat

import (
	"fmt"
	"maps"
	"slices"

	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/genai-io/sdk-go/pkg/ai/catalog"
	"github.com/genai-io/sdk-go/pkg/ai/endpoint"
)

// CatalogVendor builds the dynamic catalog.Vendor a later registration can
// hand to San's vendor adapter. It does not register the vendor in the SDK's
// package-private catalog table: catalog.Find cannot see it, so callers should
// use the returned value directly (for example with EndpointConfig).
func (s ProviderSpec) CatalogVendor() (catalog.Vendor, error) {
	api := s.Protocol.SDKAPI()
	if api == "" {
		if s.Protocol == ProtocolAmazonBedrock {
			return catalog.Vendor{}, fmt.Errorf("opencodecompat: provider %q speaks amazon-bedrock, which has no SDK ai driver yet", s.ID)
		}
		return catalog.Vendor{}, fmt.Errorf("opencodecompat: provider %q has unsupported protocol %q", s.ID, s.Protocol)
	}
	return catalog.Vendor{
		ID:          s.ID,
		DisplayName: s.Name,
		API:         api,
		BaseURL:     s.BaseURL,
		KeyEnv:      slices.Clone(s.EnvVars),
		Headers:     maps.Clone(s.Headers),
		Compat:      defaultCompat(s.Protocol),
	}, nil
}

func defaultCompat(p Protocol) any {
	switch p {
	case ProtocolOpenAIChat, ProtocolOpenAICompatible:
		return ai.OpenAIChatCompat{}
	case ProtocolOpenAIResponses, ProtocolAzure:
		return ai.OpenAIResponsesCompat{}
	case ProtocolAnthropic:
		return ai.AnthropicCompat{}
	case ProtocolGoogle, ProtocolGoogleVertex:
		return ai.GoogleCompat{}
	default:
		return nil
	}
}

// AIModels converts the plan's models into SDK ai.Models carrying the
// provider's protocol, base URL, limits, pricing, input modalities and
// model options. Model-level options are not copied into SamplingParams.
func (s ProviderSpec) AIModels() ([]ai.Model, error) {
	api := s.Protocol.SDKAPI()
	if api == "" {
		if s.Protocol == ProtocolAmazonBedrock {
			return nil, fmt.Errorf("opencodecompat: provider %q speaks amazon-bedrock, which has no SDK ai driver yet", s.ID)
		}
		return nil, fmt.Errorf("opencodecompat: provider %q has unsupported protocol %q", s.ID, s.Protocol)
	}
	compat := defaultCompat(s.Protocol)
	out := make([]ai.Model, 0, len(s.Models))
	for _, cm := range s.Models {
		name := cm.Name
		if name == "" {
			name = cm.ID
		}
		m := ai.Model{
			ID:            cm.ID,
			Name:          name,
			Description:   cm.Description,
			Vendor:        s.ID,
			API:           api,
			BaseURL:       s.BaseURL,
			Headers:       maps.Clone(s.Headers),
			ContextWindow: cm.Limit.Context,
			MaxOutput:     cm.Limit.Output,
			Input:         toAIModalities(cm.Modalities.Input),
			Compat:        compat,
		}
		if cm.Cost.Input != 0 || cm.Cost.Output != 0 || cm.Cost.CacheRead != 0 || cm.Cost.CacheWrite != 0 {
			m.Pricing = ai.Pricing{
				Currency:   ai.USD,
				Input:      cm.Cost.Input,
				Output:     cm.Cost.Output,
				CacheRead:  cm.Cost.CacheRead,
				CacheWrite: cm.Cost.CacheWrite,
			}
		}
		switch cm.Status {
		case "beta", "alpha", "preview":
			m.Stage = ai.StagePreview
		case "deprecated":
			m.Stage = ai.StageDeprecated
		case "retired":
			m.Stage = ai.StageRetired
		}
		if cm.Reasoning {
			m.Reasoning = reasoningLevels(cm, m.WireEfforts())
		}
		out = append(out, m)
	}
	return out, nil
}

func toAIModalities(names []string) []ai.Modality {
	var out []ai.Modality
	for _, name := range names {
		kind := ai.Modality(name)
		switch kind {
		case ai.ModalityText, ai.ModalityImage, ai.ModalityAudio, ai.ModalityVideo, ai.ModalityPDF:
			if !slices.Contains(out, kind) {
				out = append(out, kind)
			}
		}
	}
	return out
}

func reasoningLevels(m CatalogModel, wire []ai.Effort) []ai.ReasoningLevel {
	hasToggle := false
	var named []ai.Effort
	for _, opt := range m.ReasoningOptions {
		switch opt.Type {
		case "toggle":
			hasToggle = true
		case "effort":
			for _, value := range opt.Values {
				effort := ai.Effort(value)
				if effort.Valid() && effort != ai.EffortDefault && effort != ai.EffortOff && !slices.Contains(named, effort) {
					named = append(named, effort)
				}
			}
		}
	}
	offered := wire
	if len(named) > 0 {
		offered = slices.DeleteFunc(slices.Clone(wire), func(e ai.Effort) bool {
			if e == ai.EffortOff {
				return !hasToggle
			}
			return !slices.Contains(named, e)
		})
		if !slices.ContainsFunc(offered, func(e ai.Effort) bool { return e != ai.EffortOff }) {
			offered = append(offered, named[len(named)-1])
		}
	} else if hasToggle && len(offered) == 0 {
		offered = []ai.Effort{ai.EffortOff, ai.EffortHigh}
	}
	if len(offered) == 0 {
		return nil
	}
	levels := make([]ai.ReasoningLevel, len(offered))
	for i, effort := range offered {
		levels[i] = ai.ReasoningLevel{Effort: effort}
	}
	return levels
}

// EndpointConfig builds the endpoint.Config for one provider: its protocol,
// base URL, headers, API key and converted models. The credential is supplied
// by the caller so a plan can be redacted before registration.
func (s ProviderSpec) EndpointConfig(apiKey string) (endpoint.Config, error) {
	vendor, err := s.CatalogVendor()
	if err != nil {
		return endpoint.Config{}, err
	}
	models, err := s.AIModels()
	if err != nil {
		return endpoint.Config{}, err
	}
	return endpoint.Config{
		ID:      s.ID,
		Name:    s.Name,
		BaseURL: s.BaseURL,
		APIKey:  apiKey,
		Headers: maps.Clone(s.Headers),
		API:     vendor.API,
		Models:  models,
	}, nil
}
