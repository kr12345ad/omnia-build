package opencodecompat

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseAndLoadAuthFixture(t *testing.T) {
	path := filepath.Join("testdata", "auth.json")
	store, err := LoadAuthFile(path)
	if err != nil {
		t.Fatalf("LoadAuthFile: %v", err)
	}
	if store.Source != path {
		t.Fatalf("source = %q, want %q", store.Source, path)
	}
	if !slices.Equal(store.ProviderIDs(), []string{"acme", "github-copilot", "openai"}) {
		t.Fatalf("provider ids = %v", store.ProviderIDs())
	}

	api := store.AuthFor("acme")
	if api.Type != AuthTypeAPI || api.Key != "sk-acme-secret" || !api.Present() {
		t.Fatalf("api auth = %+v", api)
	}
	oauth := store.AuthFor("openai")
	if oauth.Type != AuthTypeOAuth || oauth.Access != "access-secret" ||
		oauth.Refresh != "refresh-secret" || oauth.Expires != 1799999999000 ||
		oauth.AccountID != "acct-123" || !oauth.Present() {
		t.Fatalf("oauth auth = %+v", oauth)
	}
	wellknown := store.AuthFor("github-copilot")
	if wellknown.Type != AuthTypeWellKnown || wellknown.Key != "wk-key-secret" ||
		wellknown.Token != "wk-token-secret" || !wellknown.Present() {
		t.Fatalf("wellknown auth = %+v", wellknown)
	}
	redacted := api.Redacted()
	if redacted.Present() || redacted.Key != "" || redacted.Type != AuthTypeAPI {
		t.Fatalf("redacted auth = %+v", redacted)
	}
}

func TestLoadAuthMissingFileIsEmpty(t *testing.T) {
	store, err := LoadAuthFile(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("LoadAuthFile(missing): %v", err)
	}
	if len(store.Entries) != 0 {
		t.Fatalf("entries = %v, want empty", store.Entries)
	}
}

func TestLoadAuthPrecedenceAndEnvContent(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	defaultPath := DefaultAuthPath(home)
	if defaultPath != filepath.Join(home, ".local", "share", "opencode", "auth.json") {
		t.Fatalf("DefaultAuthPath = %q", defaultPath)
	}
	if err := os.MkdirAll(filepath.Dir(defaultPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultPath, []byte(`{"home":{"type":"api","key":"home-key"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	explicit := filepath.Join(root, "explicit.json")
	if err := os.WriteFile(explicit, []byte(`{"explicit":{"type":"api","key":"explicit-key"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default path under HomeDir.
	store, err := LoadAuth(AuthOptions{HomeDir: home, Getenv: emptyGetenv})
	if err != nil {
		t.Fatalf("LoadAuth default: %v", err)
	}
	if got := store.AuthFor("home"); got.Key != "home-key" {
		t.Fatalf("default auth = %+v", got)
	}

	// OPENCODE_AUTH_CONTENT overrides the auth file.
	env := func(key string) string {
		if key == "OPENCODE_AUTH_CONTENT" {
			return `{"env":{"type":"wellknown","key":"env-key","token":"env-token"}}`
		}
		return ""
	}
	store, err = LoadAuth(AuthOptions{HomeDir: home, Getenv: env})
	if err != nil {
		t.Fatalf("LoadAuth env: %v", err)
	}
	if store.Source != "OPENCODE_AUTH_CONTENT" {
		t.Fatalf("env source = %q", store.Source)
	}
	if got := store.AuthFor("env"); got.Key != "env-key" || got.Token != "env-token" {
		t.Fatalf("env auth = %+v", got)
	}

	// Explicit Path overrides env.
	store, err = LoadAuth(AuthOptions{HomeDir: home, Path: explicit, Getenv: env})
	if err != nil {
		t.Fatalf("LoadAuth explicit path: %v", err)
	}
	if got := store.AuthFor("explicit"); got.Key != "explicit-key" {
		t.Fatalf("explicit auth = %+v", got)
	}

	// Explicit Content overrides everything.
	store, err = LoadAuth(AuthOptions{
		HomeDir: home, Path: explicit, Getenv: env,
		Content: `{"inline":{"type":"api","key":"inline-key"}}`,
	})
	if err != nil {
		t.Fatalf("LoadAuth inline: %v", err)
	}
	if got := store.AuthFor("inline"); got.Key != "inline-key" {
		t.Fatalf("inline auth = %+v", got)
	}
}

func TestAuthErrorsSanitized(t *testing.T) {
	malformed := []byte(`{"acme":{"type":"api","key":"sk-auth-secret"} "broken":`)
	_, err := ParseAuth(malformed)
	if err == nil {
		t.Fatal("ParseAuth(malformed) error = nil, want error")
	}
	if strings.Contains(err.Error(), "sk-auth-secret") {
		t.Fatalf("malformed auth error leaked secret: %v", err)
	}
	if !strings.Contains(err.Error(), "line") {
		t.Fatalf("error lacks line position: %v", err)
	}

	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"acme":{"type":"api","key":`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadAuthFile(path)
	if err == nil {
		t.Fatal("LoadAuthFile(malformed) error = nil, want error")
	}
	if !strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "sk-") {
		t.Fatalf("auth file error = %v", err)
	}

	_, err = ParseAuth([]byte(`{"acme":{"type":"api","key":{"nested":"sk-secret"}}}`))
	if err == nil {
		t.Fatal("ParseAuth(type error) error = nil, want error")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("auth parse error leaked secret: %v", err)
	}

	_, err = ParseAuth([]byte(`{"acme":{"type":"mystery","key":"sk-secret"}}`))
	if err == nil {
		t.Fatal("ParseAuth(unknown type) error = nil, want error")
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Fatalf("unknown type error leaked secret: %v", err)
	}
}

func emptyGetenv(string) string { return "" }
