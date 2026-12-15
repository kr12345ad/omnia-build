package opencodecompat

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// AuthType is the credential kind OpenCode stores for a provider.
type AuthType string

const (
	// AuthTypeAPI is an API key credential.
	AuthTypeAPI AuthType = "api"
	// AuthTypeOAuth is an OAuth credential with access and refresh tokens.
	AuthTypeOAuth AuthType = "oauth"
	// AuthTypeWellKnown is a well-known token/key credential.
	AuthTypeWellKnown AuthType = "wellknown"
)

// Auth is one OpenCode provider credential. It is a value type with exported
// secret fields because a caller will eventually register it; never log a Plan
// without calling Redacted first, and errors from this package never include
// any of these values.
type Auth struct {
	Type          AuthType `json:"type,omitempty"`
	Key           string   `json:"key,omitempty"`
	Token         string   `json:"token,omitempty"`
	Access        string   `json:"access,omitempty"`
	Refresh       string   `json:"refresh,omitempty"`
	Expires       int64    `json:"expires,omitempty"`
	AccountID     string   `json:"accountId,omitempty"`
	EnterpriseURL string   `json:"enterpriseUrl,omitempty"`
}

// Present reports whether the credential carries any usable secret or token.
func (a Auth) Present() bool {
	return a.Type != "" && (a.Key != "" || a.Token != "" || a.Access != "" || a.Refresh != "")
}

// Redacted returns a copy with secret values removed.
func (a Auth) Redacted() Auth {
	a.Key = ""
	a.Token = ""
	a.Access = ""
	a.Refresh = ""
	a.AccountID = ""
	a.EnterpriseURL = ""
	return a
}

// AuthStore is the parsed contents of OpenCode's auth.json.
type AuthStore struct {
	Entries map[string]Auth
	Source  string
}

// AuthOptions selects the OpenCode credential source. Precedence matches
// OpenCode: explicit Content, explicit Path, OPENCODE_AUTH_CONTENT, then
// ~/.local/share/opencode/auth.json. Missing files are treated as empty.
type AuthOptions struct {
	Path    string
	HomeDir string
	Content string
	Getenv  func(string) string
}

// DefaultAuthPath returns ~/.local/share/opencode/auth.json under homeDir.
func DefaultAuthPath(homeDir string) string {
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".local", "share", "opencode", "auth.json")
}

// LoadAuth reads OpenCode credentials according to opts.
func LoadAuth(opts AuthOptions) (*AuthStore, error) {
	if opts.Content != "" {
		return LoadAuthContent(opts.Content, "inline")
	}
	if opts.Path != "" {
		return LoadAuthFile(opts.Path)
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if content := getenv("OPENCODE_AUTH_CONTENT"); strings.TrimSpace(content) != "" {
		return LoadAuthContent(content, "OPENCODE_AUTH_CONTENT")
	}
	homeDir := opts.HomeDir
	if homeDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			homeDir = home
		}
	}
	if path := DefaultAuthPath(homeDir); path != "" {
		return LoadAuthFile(path)
	}
	return &AuthStore{Entries: map[string]Auth{}}, nil
}

// LoadAuthFile reads an OpenCode auth.json file. A missing file is an empty
// credential store, not an error; a malformed file is an error with no secret
// values echoed.
func LoadAuthFile(path string) (*AuthStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &AuthStore{Entries: map[string]Auth{}, Source: path}, nil
		}
		return nil, fmt.Errorf("opencodecompat: reading auth: %w", err)
	}
	store, err := ParseAuth(data)
	if err != nil {
		return nil, fmt.Errorf("opencodecompat: auth %s: %w", path, err)
	}
	store.Source = path
	return store, nil
}

// LoadAuthContent parses auth JSON from an inline string, such as
// OPENCODE_AUTH_CONTENT. source names the origin in errors.
func LoadAuthContent(content, source string) (*AuthStore, error) {
	store, err := ParseAuth([]byte(content))
	if err != nil {
		if source != "" {
			return nil, fmt.Errorf("opencodecompat: auth %s: %w", source, err)
		}
		return nil, fmt.Errorf("opencodecompat: auth: %w", err)
	}
	store.Source = source
	return store, nil
}

// ParseAuth parses OpenCode auth.json bytes.
func ParseAuth(data []byte) (*AuthStore, error) {
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			line, col := offsetLineCol(data, syntax.Offset)
			return nil, fmt.Errorf("invalid JSON at line %d, column %d", line, col)
		}
		return nil, fmt.Errorf("auth must be a JSON object")
	}
	if rows == nil {
		return nil, fmt.Errorf("auth must be a JSON object")
	}
	out := &AuthStore{Entries: make(map[string]Auth, len(rows))}
	ids := slices.Sorted(maps.Keys(rows))
	for _, id := range ids {
		var raw struct {
			Type          AuthType `json:"type"`
			Key           string   `json:"key"`
			Token         string   `json:"token"`
			Access        string   `json:"access"`
			Refresh       string   `json:"refresh"`
			Expires       float64  `json:"expires"`
			AccountID     string   `json:"accountId"`
			EnterpriseURL string   `json:"enterpriseUrl"`
		}
		if err := json.Unmarshal(rows[id], &raw); err != nil {
			// Deliberately do not include the decoder error or entry bytes:
			// either may contain credential material.
			return nil, fmt.Errorf("auth entry %q is malformed", id)
		}
		switch raw.Type {
		case AuthTypeAPI, AuthTypeOAuth, AuthTypeWellKnown:
		case "":
			return nil, fmt.Errorf("auth entry %q is missing type", id)
		default:
			return nil, fmt.Errorf("auth entry %q has unsupported type %q", id, raw.Type)
		}
		out.Entries[id] = Auth{
			Type:          raw.Type,
			Key:           raw.Key,
			Token:         raw.Token,
			Access:        raw.Access,
			Refresh:       raw.Refresh,
			Expires:       int64(raw.Expires),
			AccountID:     raw.AccountID,
			EnterpriseURL: raw.EnterpriseURL,
		}
	}
	return out, nil
}

// AuthFor returns the credential for provider id, or the zero Auth.
func (s *AuthStore) AuthFor(id string) Auth {
	if s == nil {
		return Auth{}
	}
	return s.Entries[id]
}

// ProviderIDs returns the providers with credentials in sorted order.
func (s *AuthStore) ProviderIDs() []string {
	if s == nil {
		return nil
	}
	ids := make([]string, 0, len(s.Entries))
	for id := range s.Entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
