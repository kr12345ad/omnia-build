package llm

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/genai-io/sdk-go/pkg/ai"

	"github.com/genai-io/san/internal/opencodecompat"
)

// OpenCodeImportResult is what one read-only OpenCode import registered.
type OpenCodeImportResult struct {
	Plan        *opencodecompat.Plan
	Registered  []ProviderID
	Skipped     []string
	Unsupported []string
	Failed      []string
}

// ImportOpenCodeProviders reads OpenCode's catalog/config/auth and registers
// every supported provider San does not already know. It never writes OpenCode
// files or the secret store: API keys imported from auth.json are held by the
// dynamic provider for this process, and a restart re-imports them.
func ImportOpenCodeProviders(opts opencodecompat.ImportOptions) (OpenCodeImportResult, error) {
	plan, err := opencodecompat.Import(opts)
	if err != nil {
		return OpenCodeImportResult{}, err
	}
	result := OpenCodeImportResult{Plan: plan}
	for _, spec := range plan.Providers {
		if !spec.Supported() || spec.Protocol.SDKAPI() == "" {
			result.Unsupported = append(result.Unsupported, spec.ID)
			continue
		}
		// Vertex needs a project/region and Bedrock needs SigV4; neither is a
		// plain dynamic vendor yet. Keep them in the plan so the UI can explain
		// the gap instead of registering a provider that cannot open.
		if spec.Protocol == opencodecompat.ProtocolGoogleVertex {
			result.Unsupported = append(result.Unsupported, spec.ID)
			continue
		}
		if _, exists := GetMeta(ProviderID(spec.ID), AuthAPIKey); exists {
			result.Skipped = append(result.Skipped, spec.ID)
			continue
		}
		models := agentOpenCodeModels(spec.Models)
		if len(models) == 0 {
			result.Skipped = append(result.Skipped, spec.ID)
			continue
		}
		spec.Models = models
		aiModels, err := spec.AIModels()
		if err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", spec.ID, err))
			continue
		}
		err = RegisterDynamic(DynamicSpec{
			ID:       spec.ID,
			Name:     spec.Name,
			Protocol: spec.Protocol.SDKAPI(),
			BaseURL:  spec.BaseURL,
			APIKey:   openCodeAPIKey(spec.Auth),
			EnvVars:  spec.EnvVars,
			Headers:  openCodeHeaders(spec.ID, spec.Headers),
			Models:   aiModels,
			Compat:   openCodeCompat(spec.Protocol),
			Order:    200,
		})
		if err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", spec.ID, err))
			continue
		}
		result.Registered = append(result.Registered, ProviderID(spec.ID))
	}
	return result, nil
}

func openCodeAPIKey(auth opencodecompat.Auth) string {
	switch auth.Type {
	case opencodecompat.AuthTypeAPI:
		return auth.Key
	case opencodecompat.AuthTypeOAuth:
		return auth.Access
	case opencodecompat.AuthTypeWellKnown:
		if auth.Token != "" {
			return auth.Token
		}
		return auth.Key
	default:
		return ""
	}
}

func openCodeCompat(protocol opencodecompat.Protocol) any {
	switch protocol {
	case opencodecompat.ProtocolOpenAIChat, opencodecompat.ProtocolOpenAICompatible:
		return ai.OpenAIChatCompat{}
	case opencodecompat.ProtocolOpenAIResponses, opencodecompat.ProtocolAzure:
		return ai.OpenAIResponsesCompat{}
	case opencodecompat.ProtocolAnthropic:
		return ai.AnthropicCompat{}
	case opencodecompat.ProtocolGoogle:
		return ai.GoogleCompat{}
	default:
		return nil
	}
}

// openCodeHeaders adds the headers OpenCode's Go gateway uses to identify a
// coding-agent client and keep prompt-cache routing stable. The session ID is
// process-local for now; a later turn-header hook can make it per conversation.
func openCodeHeaders(providerID string, headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers)+3)
	for key, value := range headers {
		out[key] = value
	}
	if providerID != "opencode" && providerID != "opencode-go" {
		return out
	}
	out["x-opencode-session"] = openCodeSessionID()
	out["x-opencode-client"] = "omnia-build"
	out["User-Agent"] = "omnia-build/0.1"
	return out
}

func openCodeSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "ses_" + hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("ses_%d", time.Now().UnixNano())
}

func agentOpenCodeModels(models []opencodecompat.CatalogModel) []opencodecompat.CatalogModel {
	out := make([]opencodecompat.CatalogModel, 0, len(models))
	for _, model := range models {
		if !model.ToolCall {
			continue
		}
		if len(model.Modalities.Output) > 0 && !slices.Contains(model.Modalities.Output, "text") {
			continue
		}
		out = append(out, model)
	}
	return out
}
