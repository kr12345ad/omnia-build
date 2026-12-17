package mcp

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// marketplaceCatalogJSON is the checked-in MCP Marketplace catalog mirrored from
// the Omnia desktop app (packages/app/src/mcp/marketplace.json). The generator
// script pulls runnable servers from the official MCP registry and the Docker
// MCP catalog and joins npm weekly downloads for popularity. It is embedded so
// browsing works offline and never delays startup: decoding happens lazily the
// first time the marketplace is opened.
//
//go:embed marketplace.json
var marketplaceCatalogJSON []byte

// MarketplaceEnvVar describes one environment variable an MCP server accepts.
type MarketplaceEnvVar struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// MarketplaceServer is one runnable row of the MCP Marketplace catalog.
type MarketplaceServer struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Category    string              `json:"category"`
	Command     []string            `json:"command"`
	Env         []MarketplaceEnvVar `json:"env,omitempty"`
	Popularity  int                 `json:"popularity,omitempty"`
	Homepage    string              `json:"homepage,omitempty"`
}

// MarketplaceCatalog is the on-disk catalog envelope.
type MarketplaceCatalog struct {
	Version   int                 `json:"version"`
	Generated string              `json:"generated"`
	Servers   []MarketplaceServer `json:"servers"`
}

// MarketplaceFilter selects, orders, and slices marketplace rows the same way
// the Omnia desktop Marketplace does. An empty Sort keeps the input order (the
// embedded catalog is already ordered by popularity).
type MarketplaceFilter struct {
	Query    string
	Category string // "" or "all" keeps every category
	Runtime  string // "" or "all" keeps every runtime
	Sort     string // "popular", "name", or "" to keep input order
	Offset   int
	Limit    int // <= 0 returns every match from Offset
}

// MarketplaceResults is a page of filtered servers plus the unsliced total.
type MarketplaceResults struct {
	Servers []MarketplaceServer
	Total   int
}

var (
	marketplaceOnce    sync.Once
	marketplaceServers []MarketplaceServer
	marketplaceErr     error
)

// LoadMarketplaceCatalog decodes the embedded catalog once and returns the
// cached server slice ordered by popularity (then name and id).
func LoadMarketplaceCatalog() ([]MarketplaceServer, error) {
	marketplaceOnce.Do(func() {
		var catalog MarketplaceCatalog
		if err := json.Unmarshal(marketplaceCatalogJSON, &catalog); err != nil {
			marketplaceErr = fmt.Errorf("decode MCP Marketplace catalog: %w", err)
			return
		}
		if len(catalog.Servers) == 0 {
			marketplaceErr = errors.New("MCP Marketplace catalog is empty")
			return
		}
		servers := catalog.Servers
		sort.SliceStable(servers, func(i, j int) bool {
			a, b := servers[i], servers[j]
			if a.Popularity != b.Popularity {
				return a.Popularity > b.Popularity
			}
			if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
				return an < bn
			}
			return a.ID < b.ID
		})
		marketplaceServers = servers
	})
	return marketplaceServers, marketplaceErr
}

// MarketplaceCategories returns "all" followed by the categories present in the
// catalog, sorted.
func MarketplaceCategories(servers []MarketplaceServer) []string {
	seen := make(map[string]struct{})
	for _, server := range servers {
		if server.Category != "" {
			seen[server.Category] = struct{}{}
		}
	}
	cats := make([]string, 0, len(seen)+1)
	cats = append(cats, "all")
	rest := make([]string, 0, len(seen))
	for cat := range seen {
		rest = append(rest, cat)
	}
	sort.Strings(rest)
	return append(cats, rest...)
}

// MarketplaceCategoryLabel returns the human label used by the Omnia desktop
// Marketplace for a category key.
func MarketplaceCategoryLabel(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "", "all":
		return "All"
	case "devtools":
		return "Developer tools"
	case "productivity":
		return "Productivity"
	case "ai":
		return "AI & memory"
	case "search":
		return "Search & research"
	case "other":
		return "Other"
	case "media":
		return "Design & media"
	case "browser":
		return "Browser & automation"
	case "database":
		return "Databases"
	case "communication":
		return "Communication"
	case "finance":
		return "Finance"
	case "data":
		return "Data & analytics"
	default:
		return capitalizeCategory(category)
	}
}

func capitalizeCategory(category string) string {
	runes := []rune(strings.TrimSpace(category))
	if len(runes) == 0 {
		return ""
	}
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

// MarketplaceRuntime classifies a server by how its command is launched.
func MarketplaceRuntime(server MarketplaceServer) string {
	if len(server.Command) == 0 {
		return "other"
	}
	switch server.Command[0] {
	case "npx":
		return "node"
	case "uvx":
		return "python"
	case "docker":
		return "docker"
	default:
		return "other"
	}
}

// MarketplaceRuntimeLabel returns the human label for a runtime key.
func MarketplaceRuntimeLabel(runtime string) string {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "node":
		return "Node.js"
	case "python":
		return "Python"
	case "docker":
		return "Docker"
	case "all", "":
		return "All runtimes"
	default:
		return "Other"
	}
}

// MarketplaceCommandKey is the command line identity used to match catalog
// entries with configured servers.
func MarketplaceCommandKey(command []string) string {
	return strings.Join(command, " ")
}

// MarketplaceCommandKeyForConfig returns the command line for a configured
// stdio server (or its URL when no command is set).
func MarketplaceCommandKeyForConfig(cfg ServerConfig) string {
	if strings.TrimSpace(cfg.Command) == "" {
		return strings.TrimSpace(cfg.URL)
	}
	parts := make([]string, 0, 1+len(cfg.Args))
	parts = append(parts, cfg.Command)
	parts = append(parts, cfg.Args...)
	return strings.TrimSpace(strings.Join(parts, " "))
}

// MarketplaceIndexByCommand maps catalog command keys to their entries.
func MarketplaceIndexByCommand(servers []MarketplaceServer) map[string]MarketplaceServer {
	index := make(map[string]MarketplaceServer, len(servers))
	for _, server := range servers {
		index[MarketplaceCommandKey(server.Command)] = server
	}
	return index
}

// MarketplaceFilterServers filters and orders servers. Multi-word queries match
// when every whitespace-separated token appears in the server's searchable text
// (name, description, id, command, category, or runtime).
func MarketplaceFilterServers(servers []MarketplaceServer, filter MarketplaceFilter) MarketplaceResults {
	category := strings.ToLower(strings.TrimSpace(filter.Category))
	runtime := strings.ToLower(strings.TrimSpace(filter.Runtime))
	if runtime == "" {
		runtime = "all"
	}
	needles := strings.Fields(strings.ToLower(strings.TrimSpace(filter.Query)))
	matches := make([]MarketplaceServer, 0, len(servers))
	for _, server := range servers {
		if category != "" && category != "all" && strings.ToLower(server.Category) != category {
			continue
		}
		if runtime != "all" && MarketplaceRuntime(server) != runtime {
			continue
		}
		if len(needles) > 0 {
			hay := strings.ToLower(marketplaceSearchBase(server))
			matched := true
			for _, needle := range needles {
				if !strings.Contains(hay, needle) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		matches = append(matches, server)
	}

	switch strings.ToLower(strings.TrimSpace(filter.Sort)) {
	case "name":
		sort.SliceStable(matches, func(i, j int) bool {
			a, b := matches[i], matches[j]
			if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
				return an < bn
			}
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.ID < b.ID
		})
	case "popular":
		sort.SliceStable(matches, func(i, j int) bool {
			a, b := matches[i], matches[j]
			if a.Popularity != b.Popularity {
				return a.Popularity > b.Popularity
			}
			if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
				return an < bn
			}
			return a.ID < b.ID
		})
	}

	total := len(matches)
	offset := max(0, filter.Offset)
	if offset >= total {
		return MarketplaceResults{Servers: []MarketplaceServer{}, Total: total}
	}
	end := total
	if filter.Limit > 0 && offset+filter.Limit < end {
		end = offset + filter.Limit
	}
	page := matches[offset:end]
	if page == nil {
		page = []MarketplaceServer{}
	}
	return MarketplaceResults{Servers: page, Total: total}
}

// MarketplaceFormatPopularity shortens download counts the way the desktop app
// does ("42k", "1.5M").
func MarketplaceFormatPopularity(value int) string {
	if value <= 0 {
		return ""
	}
	if value >= 1_000_000 {
		return strconv.FormatFloat(math.Round(float64(value)/100_000)/10, 'f', -1, 64) + "M"
	}
	if value >= 1_000 {
		return strconv.FormatFloat(math.Round(float64(value)/100)/10, 'f', -1, 64) + "k"
	}
	return strconv.Itoa(value)
}

// MarketplaceServerKey derives a short, lowercase, filesystem-safe config key
// from a catalog server's install command.
func MarketplaceServerKey(server MarketplaceServer) string {
	target := server.Name
	if len(server.Command) > 0 {
		target = server.Command[len(server.Command)-1]
	}
	parts := strings.Split(target, "/")
	if len(server.Command) > 0 && server.Command[0] == "docker" {
		parts = parts[len(parts)-1:]
	}
	key := strings.ToLower(strings.Join(parts, "-"))
	key = strings.TrimPrefix(key, "@")
	var b strings.Builder
	lastDash := false
	for _, r := range key {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if valid {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "mcp-server"
	}
	return out
}

// UniqueMarketplaceServerKey appends -2, -3, ... until key is unused.
func UniqueMarketplaceServerKey(taken []string, key string) string {
	if key == "" {
		key = "mcp-server"
	}
	used := make(map[string]struct{}, len(taken))
	for _, name := range taken {
		used[name] = struct{}{}
	}
	if _, exists := used[key]; !exists {
		return key
	}
	for index := 2; ; index++ {
		candidate := key + "-" + strconv.Itoa(index)
		if _, exists := used[candidate]; !exists {
			return candidate
		}
	}
}

// MarketplaceServerConfig converts a catalog entry and user-entered environment
// into San's MCP server configuration. Empty environment values are omitted.
func MarketplaceServerConfig(server MarketplaceServer, env map[string]string) ServerConfig {
	cfg := ServerConfig{}
	if len(server.Command) > 0 {
		cfg.Type = TransportSTDIO
		cfg.Command = server.Command[0]
		if len(server.Command) > 1 {
			cfg.Args = append([]string(nil), server.Command[1:]...)
		}
	}
	if len(env) > 0 {
		values := make(map[string]string, len(env))
		for key, value := range env {
			key = strings.TrimSpace(key)
			if key == "" || value == "" {
				continue
			}
			values[key] = value
		}
		if len(values) > 0 {
			cfg.Env = values
		}
	}
	return cfg
}

// MarketplaceNeedsSettings reports whether the server declares environment
// variables worth configuring before install.
func MarketplaceNeedsSettings(server MarketplaceServer) bool {
	return len(server.Env) > 0
}

// MarketplaceSearchText is the lowercase search haystack for a catalog server.
// It includes runtime and category labels so queries like "python" or
// "databases" find matching servers.
func MarketplaceSearchText(server MarketplaceServer) string {
	return strings.ToLower(marketplaceSearchBase(server))
}

func marketplaceSearchBase(server MarketplaceServer) string {
	var b strings.Builder
	b.WriteString(server.Name)
	b.WriteByte(' ')
	b.WriteString(server.Description)
	b.WriteByte(' ')
	b.WriteString(server.ID)
	b.WriteByte(' ')
	b.WriteString(MarketplaceCommandKey(server.Command))
	b.WriteByte(' ')
	b.WriteString(server.Category)
	b.WriteByte(' ')
	b.WriteString(MarketplaceCategoryLabel(server.Category))
	b.WriteByte(' ')
	b.WriteString(MarketplaceRuntime(server))
	b.WriteByte(' ')
	b.WriteString(MarketplaceRuntimeLabel(MarketplaceRuntime(server)))
	b.WriteByte(' ')
	b.WriteString(server.Homepage)
	for _, env := range server.Env {
		b.WriteByte(' ')
		b.WriteString(env.Name)
	}
	return b.String()
}

// MarketplaceFindServer resolves a server by exact id, exact command, exact
// name, or a unique query match. Ambiguous names/queries return an error that
// lists candidate ids.
func MarketplaceFindServer(servers []MarketplaceServer, query string) (MarketplaceServer, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return MarketplaceServer{}, errors.New("specify a server id, name, or search query")
	}
	for _, server := range servers {
		if strings.EqualFold(server.ID, query) {
			return server, nil
		}
	}
	for _, server := range servers {
		if strings.EqualFold(MarketplaceCommandKey(server.Command), query) {
			return server, nil
		}
	}
	var named []MarketplaceServer
	for _, server := range servers {
		if strings.EqualFold(server.Name, query) {
			named = append(named, server)
		}
	}
	if len(named) == 1 {
		return named[0], nil
	}
	if len(named) > 1 {
		return MarketplaceServer{}, ambiguousMarketplaceError(query, named)
	}
	results := MarketplaceFilterServers(servers, MarketplaceFilter{Query: query, Sort: "popular"})
	if results.Total == 0 {
		return MarketplaceServer{}, fmt.Errorf("MCP server not found: %q", query)
	}
	if results.Total == 1 {
		return results.Servers[0], nil
	}
	return MarketplaceServer{}, ambiguousMarketplaceError(query, results.Servers)
}

func ambiguousMarketplaceError(query string, matches []MarketplaceServer) error {
	const limit = 5
	var b strings.Builder
	fmt.Fprintf(&b, "multiple MCP servers match %q — use a server id:", query)
	for index, server := range matches {
		if index >= limit {
			fmt.Fprintf(&b, "\n  … and %d more", len(matches)-limit)
			break
		}
		fmt.Fprintf(&b, "\n  %s — %s", server.ID, server.Name)
	}
	return errors.New(b.String())
}
