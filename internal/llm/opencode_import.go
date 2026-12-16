package llm

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/genai-io/sdk-go/pkg/ai"

	"github.com/genai-io/san/internal/opencodecompat"
)

// coreOpenCodeProviderIDs are the hosted OpenCode gateways that should be
// available out of the box in /providers and /models. The rest of the
// models.dev catalog stays opt-in through /providers import.
var coreOpenCodeProviderIDs = []string{"opencode-go", "opencode"}

// coreOpenCodeOnce guards EnsureOpenCodeProviders, which lazily registers the
// hosted OpenCode gateways the first time the UI or a non-interactive run
// needs the provider registry. Keeping it lazy avoids parsing the full
// models.dev catalog for commands like `omnia version`.
var coreOpenCodeOnce sync.Once

// EnsureOpenCodeProviders registers the hosted OpenCode gateways if they are
// not already known. Safe to call from any goroutine.
func EnsureOpenCodeProviders() {
	coreOpenCodeOnce.Do(registerCoreOpenCodeProviders)
}

// EnsureProvider lazily registers the hosted OpenCode gateways when id names
// one of them. Other providers are built in or were registered explicitly.
func EnsureProvider(id ProviderID) {
	if slices.Contains(coreOpenCodeProviderIDs, string(id)) {
		EnsureOpenCodeProviders()
	}
}

func registerCoreOpenCodeProviders() {
	allKnown := true
	for _, id := range coreOpenCodeProviderIDs {
		if _, exists := GetMeta(ProviderID(id), AuthAPIKey); !exists {
			allKnown = false
			break
		}
	}
	if allKnown {
		return
	}
	plan, err := opencodecompat.Import(opencodecompat.ImportOptions{})
	if err != nil {
		// A malformed local OpenCode file must not hide the hosted providers.
		emptyDir := filepath.Join(os.TempDir(), "omnia-opencode-no-config")
		plan, err = opencodecompat.Import(opencodecompat.ImportOptions{
			WorkDir:     emptyDir,
			HomeDir:     emptyDir,
			AuthContent: "{}",
		})
		if err != nil {
			plan = &opencodecompat.Plan{}
		}
	}
	byID := make(map[string]opencodecompat.ProviderSpec, len(plan.Providers))
	for _, spec := range plan.Providers {
		byID[spec.ID] = spec
	}
	catalog := opencodecompat.EmbeddedCatalog()
	for _, id := range coreOpenCodeProviderIDs {
		if _, exists := GetMeta(ProviderID(id), AuthAPIKey); exists {
			continue
		}
		spec, ok := byID[id]
		if !ok {
			// The user's OpenCode config may narrow enabled_providers; keep
			// the core gateways reachable anyway.
			spec, ok = openCodeCatalogSpec(catalog, id)
			if !ok {
				continue
			}
		}
		dyn, err := openCodeDynamicSpec(spec)
		if err != nil {
			continue
		}
		_ = RegisterDynamic(dyn)
	}
}

// openCodeCatalogSpec builds a ProviderSpec directly from the embedded catalog
// for one provider, without applying local config filters.
func openCodeCatalogSpec(catalog *opencodecompat.Catalog, id string) (opencodecompat.ProviderSpec, bool) {
	if catalog == nil {
		return opencodecompat.ProviderSpec{}, false
	}
	cp, ok := catalog.Providers[id]
	if !ok {
		return opencodecompat.ProviderSpec{}, false
	}
	resolved := opencodecompat.ResolveProvider(cp, nil, opencodecompat.Auth{})
	ids := make([]string, 0, len(cp.Models))
	for modelID := range cp.Models {
		ids = append(ids, modelID)
	}
	slices.Sort(ids)
	models := make([]opencodecompat.CatalogModel, 0, len(ids))
	for _, modelID := range ids {
		model := cp.Models[modelID]
		model.ID = modelID
		models = append(models, model)
	}
	return opencodecompat.ProviderSpec{
		ID:         id,
		Name:       resolved.Name,
		Protocol:   resolved.Protocol,
		BaseURL:    resolved.BaseURL,
		EnvVars:    resolved.EnvVars,
		Auth:       resolved.Auth,
		Headers:    resolved.Headers,
		Models:     models,
		ModelCount: len(models),
		NPM:        resolved.NPM,
		Doc:        resolved.Doc,
		Source:     "catalog",
	}, true
}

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
		dyn, err := openCodeDynamicSpec(spec)
		if errors.Is(err, errOpenCodeNoAgentModels) {
			result.Skipped = append(result.Skipped, spec.ID)
			continue
		}
		if err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", spec.ID, err))
			continue
		}
		if err := RegisterDynamic(dyn); err != nil {
			result.Failed = append(result.Failed, fmt.Sprintf("%s: %v", spec.ID, err))
			continue
		}
		result.Registered = append(result.Registered, ProviderID(spec.ID))
	}
	return result, nil
}

var errOpenCodeNoAgentModels = errors.New("opencode: provider has no agent-usable models")

// openCodeDynamicSpec converts one import plan row into the runtime
// registration handed to RegisterDynamic.
func openCodeDynamicSpec(spec opencodecompat.ProviderSpec) (DynamicSpec, error) {
	models := agentOpenCodeModels(spec.Models)
	if len(models) == 0 {
		return DynamicSpec{}, errOpenCodeNoAgentModels
	}
	spec.Models = models
	aiModels, err := spec.AIModels()
	if err != nil {
		return DynamicSpec{}, err
	}
	return DynamicSpec{
		ID:             spec.ID,
		Name:           spec.Name,
		Protocol:       spec.Protocol.SDKAPI(),
		BaseURL:        spec.BaseURL,
		APIKey:         openCodeAPIKey(spec.Auth),
		EnvVars:        spec.EnvVars,
		Headers:        openCodeHeaders(spec.ID, spec.Headers),
		SessionHeaders: openCodeSessionHeaders(spec.ID),
		Models:         aiModels,
		Compat:         openCodeCompat(spec.Protocol),
		Order:          200,
	}, nil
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

// openCodeSessionHeaders returns the per-conversation header override. The
// static headers still carry a process-local fallback for callers that do not
// provide a session ID.
func openCodeSessionHeaders(providerID string) func(string) map[string]string {
	if providerID != "opencode" && providerID != "opencode-go" {
		return nil
	}
	return func(sessionID string) map[string]string {
		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			return nil
		}
		if !strings.HasPrefix(sessionID, "ses_") {
			sessionID = "ses_" + sessionID
		}
		return map[string]string{"x-opencode-session": sessionID}
	}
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
