// Package opencodecompat imports OpenCode's provider catalog, configuration and
// credentials into a read-only plan of provider specifications that San can
// register later. It never writes OpenCode files or mutates San's global
// provider registry.
package opencodecompat

import (
	"strings"

	"github.com/genai-io/sdk-go/pkg/ai"
)

// Protocol is the wire protocol a provider speaks after its OpenCode npm
// package and base URL are resolved.
type Protocol string

const (
	// ProtocolOpenAIChat is the first-party OpenAI Chat Completions protocol.
	ProtocolOpenAIChat Protocol = "openai-chat"
	// ProtocolOpenAIResponses is the first-party OpenAI Responses protocol.
	ProtocolOpenAIResponses Protocol = "openai-responses"
	// ProtocolAnthropic is the Anthropic Messages protocol.
	ProtocolAnthropic Protocol = "anthropic"
	// ProtocolGoogle is the Google Gemini generateContent protocol.
	ProtocolGoogle Protocol = "google"
	// ProtocolGoogleVertex is Google Gemini on Vertex AI.
	ProtocolGoogleVertex Protocol = "google-vertex"
	// ProtocolAmazonBedrock is Amazon Bedrock's native model protocol.
	ProtocolAmazonBedrock Protocol = "amazon-bedrock"
	// ProtocolAzure is Azure OpenAI's endpoint protocol.
	ProtocolAzure Protocol = "azure"
	// ProtocolOpenAICompatible is the de-facto OpenAI-compatible protocol
	// spoken by providers published with @ai-sdk/openai-compatible.
	ProtocolOpenAICompatible Protocol = "openai-compatible"
	// ProtocolUnsupported is an npm package or endpoint San has no driver for.
	ProtocolUnsupported Protocol = "unsupported"
)

// String returns the protocol name.
func (p Protocol) String() string { return string(p) }

// Supported reports whether the protocol is one San recognises. Unsupported
// providers remain visible in a Plan so callers can report why they are
// skipped.
func (p Protocol) Supported() bool {
	return p != "" && p != ProtocolUnsupported
}

// SDKAPI maps a resolved protocol onto the SDK wire API San's vendor adapter
// uses. Empty means the SDK has no driver for the protocol (currently Amazon
// Bedrock, whose auth and wire format are not part of the ai driver set).
// Azure speaks the Responses wire format through the same OpenAI driver, and
// openai-compatible speaks Chat Completions.
func (p Protocol) SDKAPI() ai.API {
	switch p {
	case ProtocolOpenAIChat, ProtocolOpenAICompatible:
		return ai.APIOpenAIChat
	case ProtocolOpenAIResponses, ProtocolAzure:
		return ai.APIOpenAIResponses
	case ProtocolAnthropic:
		return ai.APIAnthropicMessages
	case ProtocolGoogle:
		return ai.APIGoogleGenAI
	case ProtocolGoogleVertex:
		return ai.APIGoogleVertex
	default:
		return ""
	}
}

// ResolveProtocol maps an OpenCode provider's npm package (and, when npm is
// absent, its API base URL) to one of San's supported protocols. Any npm
// package outside the known set resolves to ProtocolUnsupported; it is never
// guessed into compatibility merely because it exposes an HTTP endpoint.
func ResolveProtocol(npm, api string) Protocol {
	npm = strings.TrimSpace(npm)
	switch npm {
	case "@ai-sdk/openai-compatible":
		return ProtocolOpenAICompatible
	case "@ai-sdk/openai":
		return ProtocolOpenAIResponses
	case "@ai-sdk/anthropic":
		return ProtocolAnthropic
	case "@ai-sdk/google":
		return ProtocolGoogle
	case "@ai-sdk/google-vertex", "@ai-sdk/google-vertex/anthropic":
		return ProtocolGoogleVertex
	case "@ai-sdk/amazon-bedrock":
		return ProtocolAmazonBedrock
	case "@ai-sdk/azure":
		return ProtocolAzure
	case "":
		if p := inferProtocolFromAPI(api); p != ProtocolUnsupported {
			return p
		}
		if strings.TrimSpace(api) != "" {
			// A provider that publishes a base URL but no npm package is
			// treated as OpenAI-compatible only when there is no catalog npm
			// to say otherwise. This is the same fallback OpenCode users rely
			// on for hand-written custom providers.
			return ProtocolOpenAICompatible
		}
		return ProtocolUnsupported
	default:
		return ProtocolUnsupported
	}
}

// knownProviderProtocols covers San's trimmed models.dev snapshot, which keeps
// vendor IDs and models but strips npm, env and provider metadata. Full
// models.dev rows always carry npm and are resolved by npm first.
var knownProviderProtocols = map[string]Protocol{
	"anthropic":                ProtocolAnthropic,
	"anthropic-vertex":         ProtocolAnthropic,
	"openai":                   ProtocolOpenAIResponses,
	"google":                   ProtocolGoogle,
	"google-vertex":            ProtocolGoogleVertex,
	"github-copilot":           ProtocolOpenAICompatible,
	"copilot":                  ProtocolOpenAICompatible,
	"azure":                    ProtocolAzure,
	"azure-openai":             ProtocolAzure,
	"azure-cognitive-services": ProtocolAzure,
	"amazon-bedrock":           ProtocolAmazonBedrock,
	"bedrock":                  ProtocolAmazonBedrock,
	"deepseek":                 ProtocolOpenAIChat,
	"sensenova":                ProtocolOpenAIChat,
	"moonshot":                 ProtocolOpenAIChat,
	"alibaba":                  ProtocolOpenAIChat,
	"bigmodel":                 ProtocolOpenAIChat,
	"ollama":                   ProtocolOpenAIChat,
	"agnesai":                  ProtocolOpenAIChat,
	"minimax":                  ProtocolAnthropic,
	"mimo":                     ProtocolAnthropic,
	"volcengine":               ProtocolAnthropic,
}

func resolveProtocolFor(id, npm, api string) Protocol {
	if strings.TrimSpace(npm) != "" {
		return ResolveProtocol(npm, api)
	}
	if known, ok := knownProviderProtocols[strings.ToLower(strings.TrimSpace(id))]; ok {
		return known
	}
	return ResolveProtocol(npm, api)
}

func inferProtocolFromAPI(api string) Protocol {
	lower := strings.ToLower(strings.TrimSpace(api))
	if lower == "" {
		return ProtocolUnsupported
	}
	switch {
	case strings.Contains(lower, "openai.azure.com"),
		strings.Contains(lower, "cognitiveservices.azure.com"):
		return ProtocolAzure
	case strings.Contains(lower, "bedrock-runtime."), strings.Contains(lower, "bedrock."):
		return ProtocolAmazonBedrock
	case strings.Contains(lower, "aiplatform.googleapis.com"),
		strings.Contains(lower, "googleapis.com/v1/projects/"):
		return ProtocolGoogleVertex
	case strings.Contains(lower, "generativelanguage.googleapis.com"):
		return ProtocolGoogle
	case strings.Contains(lower, "api.anthropic.com"):
		return ProtocolAnthropic
	case strings.Contains(lower, "api.openai.com"):
		return ProtocolOpenAIResponses
	default:
		return ProtocolUnsupported
	}
}
