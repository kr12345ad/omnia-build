package mcp

import (
	"reflect"
	"strings"
	"testing"
)

func testMarketplaceServer(input MarketplaceServer) MarketplaceServer {
	if input.ID == "" {
		input.ID = strings.Join(input.Command, " ")
	}
	if input.Name == "" {
		input.Name = "Server"
	}
	if input.Category == "" {
		input.Category = "other"
	}
	return input
}

var (
	marketplaceGitHub = testMarketplaceServer(MarketplaceServer{
		ID:          "com.example/github",
		Name:        "GitHub",
		Description: "Repos, issues and pull requests",
		Category:    "devtools",
		Command:     []string{"npx", "-y", "@modelcontextprotocol/server-github"},
		Popularity:  42000,
	})
	marketplacePostgres = testMarketplaceServer(MarketplaceServer{
		ID:          "com.example/postgres",
		Name:        "Postgres",
		Description: "Query and inspect a Postgres database",
		Category:    "database",
		Command:     []string{"npx", "-y", "@modelcontextprotocol/server-postgres"},
	})
	marketplaceFetch = testMarketplaceServer(MarketplaceServer{
		ID:          "docker/fetch",
		Name:        "Fetch",
		Description: "Fetch a URL as markdown",
		Category:    "search",
		Command:     []string{"docker", "run", "-i", "--rm", "mcp/fetch"},
	})
)

func TestEmbeddedMarketplaceCatalogLoads(t *testing.T) {
	catalog, err := LoadMarketplaceCatalog()
	if err != nil {
		t.Fatalf("LoadMarketplaceCatalog: %v", err)
	}
	if len(catalog) != 14954 {
		t.Fatalf("catalog size = %d, want 14954", len(catalog))
	}
	ids := make(map[string]struct{}, len(catalog))
	for index, server := range catalog {
		if server.ID == "" || server.Name == "" {
			t.Fatalf("server %d missing id/name: %+v", index, server)
		}
		if len(server.Command) == 0 {
			t.Fatalf("server %s has no runnable command", server.ID)
		}
		if _, dup := ids[server.ID]; dup {
			t.Fatalf("duplicate server id %q", server.ID)
		}
		ids[server.ID] = struct{}{}
		if index > 0 && server.Popularity > catalog[index-1].Popularity {
			t.Fatalf("catalog not sorted by popularity at %d: %d > %d", index, server.Popularity, catalog[index-1].Popularity)
		}
		if MarketplaceServerKey(server) == "" {
			t.Fatalf("empty server key for %s", server.ID)
		}
	}
	if catalog[0].ID != "io.github.0xinsider/mcp" || catalog[0].Name != "0xinsider" {
		t.Fatalf("first catalog row = %+v", catalog[0])
	}
	cats := MarketplaceCategories(catalog)
	if !reflect.DeepEqual(cats[:4], []string{"all", "ai", "browser", "communication"}) {
		t.Fatalf("categories prefix = %v", cats[:4])
	}
	for _, want := range []string{"devtools", "search", "database"} {
		found := false
		for _, cat := range cats {
			if cat == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("category %q missing from %v", want, cats)
		}
	}
}

func TestMarketplaceCategoriesAndFilterMirrorDesktop(t *testing.T) {
	all := []MarketplaceServer{marketplaceGitHub, marketplacePostgres, marketplaceFetch}
	if got := MarketplaceCategories(all); !reflect.DeepEqual(got, []string{"all", "database", "devtools", "search"}) {
		t.Fatalf("categories = %v", got)
	}

	if got := MarketplaceFilterServers(all, MarketplaceFilter{}); got.Total != 3 || len(got.Servers) != 3 {
		t.Fatalf("all = %+v", got)
	}
	if got := MarketplaceFilterServers(all, MarketplaceFilter{Category: "database"}); got.Total != 1 || got.Servers[0].ID != marketplacePostgres.ID {
		t.Fatalf("category filter = %+v", got)
	}
	for _, query := range []string{"postgres", "markdown", "issue"} {
		got := MarketplaceFilterServers(all, MarketplaceFilter{Query: query})
		if got.Total != 1 {
			t.Fatalf("query %q total = %d, want 1", query, got.Total)
		}
	}
	got := MarketplaceFilterServers(all, MarketplaceFilter{Query: "GITHUB"})
	if got.Total != 1 || got.Servers[0].ID != marketplaceGitHub.ID {
		t.Fatalf("case-insensitive query = %+v", got)
	}
	got = MarketplaceFilterServers(all, MarketplaceFilter{Limit: 2})
	if got.Total != 3 || len(got.Servers) != 2 || got.Servers[0].ID != marketplaceGitHub.ID || got.Servers[1].ID != marketplacePostgres.ID {
		t.Fatalf("limit 2 = %+v", got)
	}
	got = MarketplaceFilterServers(all, MarketplaceFilter{Query: "nothing here"})
	if got.Total != 0 || len(got.Servers) != 0 {
		t.Fatalf("no match = %+v", got)
	}
}

func TestMarketplaceFilterPaginatesSearchSortAndRuntimeMirrorDesktop(t *testing.T) {
	all := make([]MarketplaceServer, 53)
	for index := range all {
		all[index] = testMarketplaceServer(MarketplaceServer{
			ID:          "catalog/server-" + string(rune('a'+index%26)) + "-" + string(rune('0'+index/26)),
			Name:        "Server " + string(rune('a'+index%26)),
			Description: "GitHub repository tools",
			Command:     []string{"npx", "-y", "@acme/server-" + string(rune('a'+index%26))},
		})
	}
	second := MarketplaceFilterServers(all, MarketplaceFilter{Query: "github acme", Limit: 24, Offset: 24})
	if second.Total != 53 || len(second.Servers) != 24 {
		t.Fatalf("second page = total %d len %d", second.Total, len(second.Servers))
	}
	tail := MarketplaceFilterServers(all, MarketplaceFilter{Query: "github acme", Limit: 24, Offset: 48})
	if tail.Total != 53 || len(tail.Servers) != 5 {
		t.Fatalf("tail page = total %d len %d", tail.Total, len(tail.Servers))
	}

	python := testMarketplaceServer(MarketplaceServer{Name: "Alpha", Command: []string{"uvx", "alpha"}, Popularity: 100})
	if MarketplaceRuntime(python) != "python" {
		t.Fatalf("python runtime = %q", MarketplaceRuntime(python))
	}
	if MarketplaceRuntime(marketplaceFetch) != "docker" || MarketplaceRuntime(marketplaceGitHub) != "node" {
		t.Fatalf("runtime classification failed")
	}
	if got := MarketplaceFilterServers([]MarketplaceServer{python, marketplaceGitHub, marketplaceFetch}, MarketplaceFilter{Runtime: "python"}); got.Total != 1 || got.Servers[0].Name != "Alpha" {
		t.Fatalf("runtime filter = %+v", got)
	}
	if got := MarketplaceFilterServers([]MarketplaceServer{python, marketplaceGitHub}, MarketplaceFilter{Sort: "popular"}); got.Servers[0].ID != marketplaceGitHub.ID {
		t.Fatalf("popular sort = %+v", got)
	}
	if got := MarketplaceFilterServers([]MarketplaceServer{marketplaceGitHub, python}, MarketplaceFilter{Sort: "name"}); got.Servers[0].Name != "Alpha" {
		t.Fatalf("name sort = %+v", got)
	}
}

func TestMarketplaceServerKeysMirrorDesktop(t *testing.T) {
	if got := MarketplaceServerKey(marketplaceGitHub); got != "modelcontextprotocol-server-github" {
		t.Fatalf("github key = %q", got)
	}
	if got := MarketplaceServerKey(marketplaceFetch); got != "fetch" {
		t.Fatalf("fetch key = %q", got)
	}
	if got := MarketplaceServerKey(testMarketplaceServer(MarketplaceServer{Command: []string{"uvx", "mcp-server-fetch"}})); got != "mcp-server-fetch" {
		t.Fatalf("uvx key = %q", got)
	}
	if got := MarketplaceServerKey(testMarketplaceServer(MarketplaceServer{Command: []string{"npx", "-y", "@scope/Pkg.Name"}})); got != "scope-pkg-name" {
		t.Fatalf("scoped key = %q", got)
	}
	if got := UniqueMarketplaceServerKey(nil, "fetch"); got != "fetch" {
		t.Fatalf("unique empty = %q", got)
	}
	if got := UniqueMarketplaceServerKey([]string{"fetch"}, "fetch"); got != "fetch-2" {
		t.Fatalf("unique one = %q", got)
	}
	if got := UniqueMarketplaceServerKey([]string{"fetch", "fetch-2"}, "fetch"); got != "fetch-3" {
		t.Fatalf("unique two = %q", got)
	}
}

func TestMarketplaceServerConfigAndFormattingMirrorDesktop(t *testing.T) {
	cfg := MarketplaceServerConfig(marketplaceFetch, nil)
	if cfg.Type != TransportSTDIO || cfg.Command != "docker" || !reflect.DeepEqual(cfg.Args, []string{"run", "-i", "--rm", "mcp/fetch"}) || len(cfg.Env) != 0 {
		t.Fatalf("fetch config = %+v", cfg)
	}
	cfg = MarketplaceServerConfig(marketplaceGitHub, map[string]string{"GITHUB_TOKEN": "secret", "EMPTY": ""})
	if !reflect.DeepEqual(cfg.Env, map[string]string{"GITHUB_TOKEN": "secret"}) {
		t.Fatalf("github env = %#v", cfg.Env)
	}
	if !MarketplaceNeedsSettings(testMarketplaceServer(MarketplaceServer{Env: []MarketplaceEnvVar{{Name: "KEY"}}})) {
		t.Fatal("server with env should need settings")
	}
	if MarketplaceNeedsSettings(marketplaceGitHub) {
		t.Fatal("server without env should not need settings")
	}
	for value, want := range map[int]string{0: "", 742: "742", 42000: "42k", 1_500_000: "1.5M"} {
		if got := MarketplaceFormatPopularity(value); got != want {
			t.Fatalf("formatPopularity(%d) = %q, want %q", value, got, want)
		}
	}
	for category, want := range map[string]string{"all": "All", "devtools": "Developer tools", "search": "Search & research", "database": "Databases", "food": "Food"} {
		if got := MarketplaceCategoryLabel(category); got != want {
			t.Fatalf("categoryLabel(%q) = %q, want %q", category, got, want)
		}
	}
	if got := MarketplaceCommandKeyForConfig(ServerConfig{Command: "npx", Args: []string{"-y", "@scope/pkg"}}); got != "npx -y @scope/pkg" {
		t.Fatalf("config command key = %q", got)
	}
}

func TestMarketplaceFindServerAndSearchText(t *testing.T) {
	envServer := testMarketplaceServer(MarketplaceServer{
		ID:          "acme/secret",
		Name:        "Secret Server",
		Description: "Uses secret values",
		Category:    "database",
		Command:     []string{"uvx", "acme-secret"},
		Env:         []MarketplaceEnvVar{{Name: "ACME_TOKEN"}},
	})
	duplicateA := testMarketplaceServer(MarketplaceServer{ID: "acme/dup-a", Name: "Duplicate", Command: []string{"npx", "dup-a"}})
	duplicateB := testMarketplaceServer(MarketplaceServer{ID: "acme/dup-b", Name: "Duplicate", Command: []string{"npx", "dup-b"}})
	servers := []MarketplaceServer{marketplaceGitHub, marketplaceFetch, envServer, duplicateA, duplicateB}

	if got, err := MarketplaceFindServer(servers, "com.example/github"); err != nil || got.ID != marketplaceGitHub.ID {
		t.Fatalf("find by id = %+v err=%v", got, err)
	}
	if got, err := MarketplaceFindServer(servers, "docker run -i --rm mcp/fetch"); err != nil || got.ID != marketplaceFetch.ID {
		t.Fatalf("find by command = %+v err=%v", got, err)
	}
	if got, err := MarketplaceFindServer(servers, "github"); err != nil || got.ID != marketplaceGitHub.ID {
		t.Fatalf("find by unique query = %+v err=%v", got, err)
	}
	if _, err := MarketplaceFindServer(servers, "Duplicate"); err == nil || !strings.Contains(err.Error(), "multiple MCP servers match") || !strings.Contains(err.Error(), "acme/dup-a") {
		t.Fatalf("ambiguous duplicate error = %v", err)
	}
	if _, err := MarketplaceFindServer(servers, "does-not-exist"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing error = %v", err)
	}
	search := MarketplaceSearchText(envServer)
	for _, needle := range []string{"python", "databases", "acme_token", "uvx acme-secret"} {
		if !strings.Contains(search, needle) {
			t.Fatalf("search text missing %q: %q", needle, search)
		}
	}
	got := MarketplaceFilterServers(servers, MarketplaceFilter{Query: "python acme_token"})
	if got.Total != 1 || got.Servers[0].ID != envServer.ID {
		t.Fatalf("multi-token runtime/env search = %+v", got)
	}
}
