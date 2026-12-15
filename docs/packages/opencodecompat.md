---
package: github.com/genai-io/san/internal/opencodecompat
layer: feature
---

# opencodecompat

Read-only importer and protocol resolver for OpenCode's models.dev catalog,
`opencode.json[c]` configuration, and `auth.json` credentials.

## Purpose

OpenCode uses the full models.dev universe (330 providers, 10,125 models) and
its own provider configuration and credential store. San speaks the same
upstream model universe through `genai-io/sdk-go` drivers, but it does not port
330 JavaScript SDKs. This package reads OpenCode's files and turns them into a
plain `Plan` of provider specifications San can register later; it owns none of
the registration wiring yet.

**Read-only guarantee.** This package never writes, creates, renames, or
deletes OpenCode files and never runs OpenCode commands. It only opens config
and auth files for reading. It does not import `internal/llm`, touch San's
global provider registry, or make network calls. Missing auth files are an
empty credential store; malformed files return errors that name the file and
line/column without echoing contents or option values. A `Plan` and its
`ProviderSpec`s contain credentials in memory, so call `Plan.Redacted()` before
logging, rendering, or sending a plan anywhere.

## Contract

The exported surface is data and functions; there is no stateful service.

```go
package opencodecompat

// Catalog: embedded full models.dev snapshot, or caller-provided JSON/reader.
func EmbeddedCatalog() *Catalog
func LoadCatalog(r io.Reader) (*Catalog, error)
func ParseCatalog(data []byte) (*Catalog, error)
func LoadCatalogFile(path string) (*Catalog, error)
func (c *Catalog) ResolveProvider(id string, cfg *ProviderConfig, auth Auth) (ResolvedProvider, bool)

// Config: JSONC-aware discovery and merge.
func DiscoverConfigFiles(workDir, homeDir string) []string
func LoadConfig(opts ConfigOptions) (*Config, error)
func LoadConfigFiles(paths []string) (*Config, error)
func ParseConfigJSONC(data []byte, source string) (*Config, error)

// Auth: api, oauth, and wellknown entries.
func DefaultAuthPath(homeDir string) string
func LoadAuth(opts AuthOptions) (*AuthStore, error)
func LoadAuthFile(path string) (*AuthStore, error)
func LoadAuthContent(content, source string) (*AuthStore, error)
func ParseAuth(data []byte) (*AuthStore, error)

// Resolver and import plan.
func ResolveProtocol(npm, api string) Protocol
func ResolveProvider(p CatalogProvider, cfg *ProviderConfig, auth Auth) ResolvedProvider
func Import(opts ImportOptions) (*Plan, error)

// Registration helpers for later dynamic registration.
func (s ProviderSpec) CatalogVendor() (catalog.Vendor, error)
func (s ProviderSpec) AIModels() ([]ai.Model, error)
func (s ProviderSpec) EndpointConfig(apiKey string) (endpoint.Config, error)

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

type Plan struct {
	Providers    []ProviderSpec
	DefaultModel string
	SmallModel   string
	ConfigFiles  []string
	AuthSource   string
}
```

`ImportOptions.Catalog` overrides the embedded snapshot; `ConfigPaths` and
`AuthPath`/`AuthContent` override discovery for tests and callers with explicit
paths. Config discovery loads global `~/.config/opencode/opencode.json[c]`
then project `opencode.json[c]` and `.opencode/opencode.json[c]`; later files
override earlier ones field by field, options merge recursively, and model
entries merge per model. `enabled_providers` restricts the plan when non-empty,
`disabled_providers` removes providers, and disabled wins when both name the
same ID. Custom provider entries (including model options and custom base URLs
and headers) join the catalog rows; `Source` records `"catalog"`, `"config"`,
or `"catalog+config"`. Unsupported providers remain in the plan with
`Protocol == ProtocolUnsupported` and `Supported() == false` so the UI can
explain why they are skipped.

Auth precedence mirrors OpenCode: explicit `Content`, explicit `Path`,
`OPENCODE_AUTH_CONTENT` (through the supplied `Getenv`, defaulting to
`os.Getenv`), then `~/.local/share/opencode/auth.json`. Auth types are `api`
(`key`), `oauth` (`access`, `refresh`, `expires`, `accountId`, plus optional
`enterpriseUrl`), and `wellknown` (`key`, `token`).

### Protocol matrix

The embedded catalog is the full models.dev response (330 providers, 10,125
models, 305 with an API base URL), stored gzipped at
`internal/opencodecompat/data/models.dev.json.gz`. The loader also accepts
San's trimmed `internal/llm/data/models.dev.json` shape (provider ID mapped to
`{models}` with no provider metadata), resolving known San IDs to their native
protocol as a fallback.

| OpenCode npm | Protocol | SDK `ai.API` | Embedded providers |
| --- | --- | --- | ---: |
| `@ai-sdk/openai-compatible` | `openai-compatible` | `openai-chat-completions` | 289 |
| `@ai-sdk/anthropic` | `anthropic` | `anthropic-messages` | 9 |
| `@ai-sdk/openai` | `openai-responses` | `openai-responses` | 7 |
| `@ai-sdk/azure` | `azure` | `openai-responses` | 2 |
| `@ai-sdk/google` | `google` | `google-genai` | 1 |
| `@ai-sdk/google-vertex`, `@ai-sdk/google-vertex/anthropic` | `google-vertex` | `google-vertex` | 2 |
| `@ai-sdk/amazon-bedrock` | `amazon-bedrock` | none (no SDK driver yet) | 1 |
| any other npm package | `unsupported` | none | 19 |
| (known San trimmed IDs) | `openai-chat`, `anthropic`, ... | `openai-chat-completions`, ... | — |

`openai-chat` is a recognised protocol and maps to
`ai.APIOpenAIChat`, but no row in the current 330-provider snapshot resolves
to it: all 289 compatible providers use `openai-compatible`, and first-party
OpenAI uses `openai-responses`. When npm is absent, resolver heuristics inspect
the API base URL (`*.openai.azure.com`, `*-aiplatform.googleapis.com`,
`generativelanguage.googleapis.com`, `api.openai.com`, `api.anthropic.com`,
`bedrock-runtime.*`) and otherwise treat a non-empty base URL as
`openai-compatible`. Unknown non-empty npm packages are never guessed into a
supported protocol.

`ResolveProvider` precedence: config `options.baseURL` (or config `api`) over
catalog `api`; config `npm` over catalog `npm`; config `env` over catalog
`env`; config `options.headers` copied verbatim; auth credential over
`options.apiKey` (which becomes an `api` Auth when no auth entry exists). It
returns ID, name, protocol, base URL, env vars, auth, headers, model count,
npm, and doc URL.

## Future `/providers import opencode` flow

The command is not wired yet. The intended flow is:

1. Call `opencodecompat.Import(opencodecompat.ImportOptions{WorkDir: cwd, HomeDir: home})`.
2. Render `plan.Redacted()`: counts by protocol, model counts per provider,
   disabled/unsupported providers, and selected defaults from `DefaultModel`
   and `SmallModel`.
3. Let the user select providers/models. Keep `plan.Auth` in memory only when
   the user chooses to connect; store credentials in San's secret store, never
   write them back to OpenCode's files.
4. Register selected supported providers through `internal/llm` (later work):
   convert each `ProviderSpec` with `CatalogVendor()` and `EndpointConfig(key)`
   (or build the equivalent `llm.Meta` + factory), register display metadata
   and a cost estimator, then persist San's own connection/model settings.

### Dynamic registration seam with sdk-go

`github.com/genai-io/sdk-go/pkg/ai/catalog` keeps its vendor table package-private
and exposes only `All`, `Find`, and `Model`; there is no dynamic
`catalog.Register`. `ProviderSpec.CatalogVendor()` therefore returns a
`catalog.Vendor` value to use directly with `Vendor.Endpoint(endpoint.Config)`
or a San adapter, not one visible to `catalog.Find`. If dynamic vendors must be
resolvable through `catalog.Find`/`catalog.Model`, add a concurrency-safe
`catalog.Register(Vendor) error` to sdk-go first.

The helpers produce a baseline vendor and endpoint config from plan data
(ID, name, protocol -> `ai.API`, base URL, headers, env vars, converted
models). Before registering, a caller must still supply the credential
(`EndpointConfig(apiKey)` or provider-specific auth), fill in SDK
`VertexEnv`/`Azure` host derivation or Bedrock support as needed, and decide
whether to reuse San's per-vendor `Compat` quirks and model lineups rather
than the zero-value protocol compat. `internal/llm.newVendorProvider` reads
`loadedModelData()[vendor.ID]` for its default baseline, so a dynamic vendor
should pass the converted models (non-nil `endpoint.Config.Models`) or add a
lineup source for its ID. San's registry already supports runtime
`llm.Register(meta, factory)`, `RegisterProviderDisplay`, and
`RegisterCostEstimator` under its own mutex; the factory should live in
`internal/llm` and keep credentials in San's secret store, never writing them
to OpenCode's files.

## Internals

- `catalog.go` embeds the gzipped full models.dev response, parses both full
  and San-trimmed shapes, and caches the parsed catalog behind a deep-cloning
  getter.
- `protocol.go` owns the npm/API-to-protocol matrix and the SDK `ai.API`
  mapping; it imports only the SDK's `ai` package.
- `config.go` normalizes JSONC (comments, trailing commas, BOM) with position
  preservation, then deep-merges raw presence-aware config layers before
  exposing typed `Config`/`ProviderConfig`/`ModelConfig`.
- `auth.go` parses `auth.json` entries without including credentials in
  errors, and selects the credential source with OpenCode's precedence.
- `import.go` unions catalog and config provider IDs, applies
  enabled/disabled filters, merges model overrides, and returns a sorted
  `Plan` plus a deep-copying `Redacted()` view.
- `conversion.go` is the small safe seam to the SDK: it maps protocols to
  `ai.API`, builds a `catalog.Vendor`, converts models to `ai.Model`, and
  produces an `endpoint.Config`. It does not add the vendor to the SDK's
  package-private catalog table.

## Lifecycle

`EmbeddedCatalog()` initializes once per process via `sync.OnceValues` and
returns a fresh copy; all other loaders are pure functions over files/readers
and safe for concurrent use. `Plan` values are snapshots owned by the caller;
`Redacted()` is a deep copy. Nothing in this package starts goroutines or
writes to disk.

## Tests

```
internal/opencodecompat/catalog_test.go  — full snapshot counts (330/10,125/289), model field parsing, trimmed snapshot shape, clone isolation.
internal/opencodecompat/protocol_test.go — npm/API protocol matrix, SDK API mapping, ResolveProvider precedence.
internal/opencodecompat/config_test.go   — JSONC comments/trailing commas, merge order, discovery paths, malformed error sanitization.
internal/opencodecompat/auth_test.go     — api/oauth/wellknown entries, source precedence, OPENCODE_AUTH_CONTENT, secret-free errors.
internal/opencodecompat/import_test.go   — fixture import plan, disabled/enabled filters, custom baseURL/headers/models, redaction, registration helpers, read-only assertion.
```

Fixtures live in `internal/opencodecompat/testdata/`.

## See Also

- Code: `internal/opencodecompat/`
- Related packages: [`packages/llm.md`](llm.md), [package map](package-map.md)
- SDK catalog: `github.com/genai-io/sdk-go/pkg/ai/catalog`,
  `github.com/genai-io/sdk-go/pkg/ai/endpoint`
