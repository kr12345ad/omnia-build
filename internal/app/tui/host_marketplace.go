package tui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/command"
	"github.com/genai-io/san/internal/mcp"
	"github.com/genai-io/tui-go"
)

const (
	marketplaceSetupActionID = "__action__"

	marketplaceUsage = "Usage:\n" +
		"  /marketplace                 browse the MCP Marketplace\n" +
		"  /marketplace <query>         browse filtered by query\n" +
		"  /marketplace installed       show installed MCP servers\n" +
		"  /marketplace install <id> [KEY=value ...]\n" +
		"  /marketplace info <id>       show server details and environment variables\n" +
		"  /marketplace test <name|id>  probe an installed server and report its health\n" +
		"  /marketplace remove <name>   remove an installed MCP server"
)

type marketplacePanelReturn struct {
	query      string
	tab        int
	selectedID string
}

type marketplaceSetupMode int

const (
	marketplaceSetupInstall marketplaceSetupMode = iota
	marketplaceSetupConfigure
)

type marketplaceSetupState struct {
	server     mcp.MarketplaceServer
	values     map[string]string
	mode       marketplaceSetupMode
	configName string
	returnTo   *marketplacePanelReturn
}

type marketplaceCatalogEntry struct {
	server     mcp.MarketplaceServer
	commandKey string
	meta       string
	hint       string
	searchText string
}

func (h *Host) handleMarketplaceCommand(args string) {
	args = strings.TrimSpace(args)
	if args == "" {
		h.openMarketplacePanel("", 0, "", "")
		return
	}
	tokens, err := command.SplitArguments(args)
	if err != nil || len(tokens) == 0 {
		h.addNotice(chat.NoticeWarning, marketplaceUsage)
		return
	}
	switch strings.ToLower(tokens[0]) {
	case "list", "browse":
		h.openMarketplacePanel("", 0, "", "")
	case "installed":
		h.openMarketplacePanel("", 1, "", "")
	case "search":
		h.openMarketplacePanel(strings.Join(tokens[1:], " "), 0, "", "")
	case "install", "add":
		h.handleMarketplaceInstallCommand(tokens[1:])
	case "remove", "uninstall":
		h.handleMarketplaceRemoveCommand(strings.Join(tokens[1:], " "))
	case "info", "show":
		h.handleMarketplaceInfoCommand(strings.Join(tokens[1:], " "))
	case "test", "check", "health":
		h.handleMarketplaceTestCommand(strings.Join(tokens[1:], " "))
	case "help", "--help", "-h":
		h.addNotice(chat.NoticeInfo, marketplaceUsage)
	default:
		h.openMarketplacePanel(args, 0, "", "")
	}
}

func (h *Host) handleMarketplaceInstallCommand(tokens []string) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	if len(tokens) == 0 {
		h.addNotice(chat.NoticeInfo, marketplaceUsage)
		return
	}
	query := tokens[0]
	env := make(map[string]string)
	for _, arg := range tokens[1:] {
		key, value, ok := strings.Cut(arg, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			h.addNotice(chat.NoticeWarning, "Environment values must use KEY=value.\n"+marketplaceUsage)
			return
		}
		env[key] = value
	}
	catalog, err := mcp.LoadMarketplaceCatalog()
	if err != nil {
		h.addNotice(chat.NoticeError, "Failed to load MCP Marketplace: "+err.Error())
		return
	}
	server, err := mcp.MarketplaceFindServer(catalog, query)
	if err != nil {
		h.addNotice(chat.NoticeWarning, err.Error())
		return
	}
	if existing, installed := h.installedServerForCatalog(server); installed {
		if len(env) > 0 {
			h.addNotice(chat.NoticeInfo, fmt.Sprintf("MCP server already installed as %s; use /marketplace installed and Ctrl+E to change its environment.", existing))
			return
		}
		h.activateInstalledMarketplaceServer(existing, nil)
		return
	}
	if len(env) == 0 && mcp.MarketplaceNeedsSettings(server) {
		h.openMarketplaceSetup(marketplaceSetupState{
			server: server,
			values: make(map[string]string),
			mode:   marketplaceSetupInstall,
		}, "", false)
		return
	}
	if _, _, err := h.installMarketplaceServer(server, env); err != nil {
		h.addNotice(chat.NoticeError, fmt.Sprintf("Failed to install MCP server %s: %v", server.Name, err))
	}
}

func (h *Host) handleMarketplaceRemoveCommand(query string) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	query = strings.TrimSpace(query)
	if query == "" {
		h.addNotice(chat.NoticeInfo, marketplaceUsage)
		return
	}
	name := query
	if _, ok := h.mcp.Config(name); !ok {
		if catalog, err := mcp.LoadMarketplaceCatalog(); err == nil {
			if server, err := mcp.MarketplaceFindServer(catalog, query); err == nil {
				if installed, ok := h.installedServerForCatalog(server); ok {
					name = installed
				}
			}
		}
	}
	if _, ok := h.mcp.Config(name); !ok {
		h.addNotice(chat.NoticeWarning, "MCP server not found: "+query)
		return
	}
	if err := h.mcp.RemoveServer(name); err != nil {
		h.addNotice(chat.NoticeError, fmt.Sprintf("Failed to remove MCP server %s: %v", name, err))
		return
	}
	delete(h.marketplaceHealth, name)
	h.syncMCPTools()
	h.addNotice(chat.NoticeSuccess, "Removed MCP server "+name)
}

func (h *Host) handleMarketplaceInfoCommand(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		h.addNotice(chat.NoticeInfo, marketplaceUsage)
		return
	}
	catalog, err := mcp.LoadMarketplaceCatalog()
	if err != nil {
		h.addNotice(chat.NoticeError, "Failed to load MCP Marketplace: "+err.Error())
		return
	}
	server, err := mcp.MarketplaceFindServer(catalog, query)
	if err != nil {
		h.addNotice(chat.NoticeWarning, err.Error())
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", server.Name)
	fmt.Fprintf(&b, "  id: %s\n", server.ID)
	fmt.Fprintf(&b, "  command: %s\n", mcp.MarketplaceCommandKey(server.Command))
	meta := []string{
		mcp.MarketplaceCategoryLabel(server.Category),
		mcp.MarketplaceRuntimeLabel(mcp.MarketplaceRuntime(server)),
	}
	if pop := mcp.MarketplaceFormatPopularity(server.Popularity); pop != "" {
		meta = append(meta, pop)
	}
	fmt.Fprintf(&b, "  %s\n", strings.Join(meta, " · "))
	if server.Homepage != "" {
		fmt.Fprintf(&b, "  homepage: %s\n", server.Homepage)
	}
	if server.Description != "" {
		fmt.Fprintf(&b, "  %s\n", server.Description)
	}
	if h.mcp != nil {
		if installed, ok := h.installedServerForCatalog(server); ok {
			fmt.Fprintf(&b, "  installed as: %s\n", installed)
		} else {
			b.WriteString("  installed: no\n")
		}
	}
	if len(server.Env) > 0 {
		fmt.Fprintf(&b, "  environment variables (%d):\n", len(server.Env))
		const limit = 12
		for index, variable := range server.Env {
			if index >= limit {
				fmt.Fprintf(&b, "    … and %d more\n", len(server.Env)-limit)
				break
			}
			tags := ""
			if variable.Required {
				tags += " · required"
			}
			if variable.Secret {
				tags += " · secret"
			}
			desc := strings.TrimSpace(variable.Description)
			if desc != "" {
				fmt.Fprintf(&b, "    %s%s — %s\n", variable.Name, tags, desc)
			} else {
				fmt.Fprintf(&b, "    %s%s\n", variable.Name, tags)
			}
		}
	}
	b.WriteString("  install: /marketplace install " + command.QuoteArgument(server.ID) + " KEY=value ...")
	h.addNotice(chat.NoticeInfo, b.String())
}

func (h *Host) handleMarketplaceTestCommand(query string) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	query = strings.TrimSpace(query)
	if query == "" {
		h.addNotice(chat.NoticeInfo, marketplaceUsage)
		return
	}
	name := query
	if _, ok := h.mcp.Config(name); !ok {
		name = ""
		if catalog, err := mcp.LoadMarketplaceCatalog(); err == nil {
			if server, err := mcp.MarketplaceFindServer(catalog, query); err == nil {
				if installed, ok := h.installedServerForCatalog(server); ok {
					name = installed
				}
			}
		}
		if name == "" {
			h.addNotice(chat.NoticeWarning, "MCP server not installed: "+query)
			return
		}
	}
	h.startMarketplaceHealthCheck(name, h.addNotice(chat.NoticeInfo, "Testing MCP server "+name+"…"))
}

// marketplaceHealthEntry is the last health probe for one installed server.
type marketplaceHealthEntry struct {
	checking bool
	result   mcp.HealthResult
}

// marketplaceHealthBadge is the short badge on an Installed row: absent until
// the server has been tested, then in flight, ok, or error.
func marketplaceHealthBadge(entry marketplaceHealthEntry) string {
	switch {
	case entry.checking:
		return "… checking"
	case entry.result.OK:
		return "✓ ok"
	default:
		return "✗ error"
	}
}

// marketplaceHealthSummary is the status line (or notice) text for a result.
func marketplaceHealthSummary(name string, result mcp.HealthResult) (string, bool) {
	if result.OK {
		noun := "tools"
		if result.ToolCount == 1 {
			noun = "tool"
		}
		return fmt.Sprintf("✓ %s healthy · %d %s · %s", name, result.ToolCount, noun, result.Latency.Round(time.Millisecond)), false
	}
	reason := strings.TrimSpace(result.Err)
	if reason == "" {
		reason = "no response"
	}
	return fmt.Sprintf("✗ %s unhealthy: %s", name, reason), true
}

// reloadMarketplacePanel repaints the open marketplace card from current
// state, preserving its selection and query.
func (h *Host) reloadMarketplacePanel() {
	if h.activeMarketplacePanel != nil && h.activeMarketplaceBuild != nil {
		h.activeMarketplacePanel.Reload(h.activeMarketplaceBuild())
	}
}

// startMarketplaceHealthCheck probes an installed server and updates its row,
// or notice for the command form. The probe starts a throwaway connection, so
// it never disturbs the live one.
func (h *Host) startMarketplaceHealthCheck(name string, notice *chat.Notice) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	cfg, ok := h.mcp.Config(name)
	if !ok {
		h.addNotice(chat.NoticeWarning, "MCP server not found: "+name)
		return
	}
	if h.marketplaceHealth == nil {
		h.marketplaceHealth = make(map[string]marketplaceHealthEntry)
	}
	if entry := h.marketplaceHealth[name]; entry.checking {
		if notice != nil {
			h.updateNotice(notice, chat.NoticeInfo, "Already testing MCP server "+name+"…")
		} else if h.activeMarketplacePanel != nil {
			h.activeMarketplacePanel.SetStatus("Already testing MCP server "+name+"…", false)
		}
		return
	}
	h.marketplaceHealth[name] = marketplaceHealthEntry{checking: true}
	h.reloadMarketplacePanel()

	check := h.marketplaceHealthFn
	probe := func() mcp.HealthResult {
		if check != nil {
			return check(context.Background(), cfg, mcp.DefaultHealthTimeout)
		}
		return mcp.CheckHealth(context.Background(), cfg, mcp.DefaultHealthTimeout)
	}
	finish := func(result mcp.HealthResult) {
		h.marketplaceHealth[name] = marketplaceHealthEntry{result: result}
		h.reloadMarketplacePanel()
		text, isErr := marketplaceHealthSummary(name, result)
		if notice != nil {
			kind := chat.NoticeSuccess
			if isErr {
				kind = chat.NoticeError
			}
			h.updateNotice(notice, kind, text)
		} else if h.activeMarketplacePanel != nil {
			h.activeMarketplacePanel.SetStatus(text, isErr)
		}
		h.engine.RequestRender()
	}
	if check != nil {
		// Deterministic in tests, the same way mcpConnectFn bypasses the goroutine.
		finish(probe())
		return
	}
	go func() {
		result := probe()
		h.engine.Update(func() { finish(result) })
	}()
}

func (h *Host) openMarketplacePanel(query string, tab int, status, selectedID string) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	catalog, err := mcp.LoadMarketplaceCatalog()
	if err != nil {
		h.addNotice(chat.NoticeError, "Failed to load MCP Marketplace: "+err.Error())
		return
	}
	entries := prepareMarketplaceEntries(catalog)
	index := mcp.MarketplaceIndexByCommand(catalog)
	byID := make(map[string]mcp.MarketplaceServer, len(catalog))
	for _, server := range catalog {
		byID[server.ID] = server
	}
	build := func() []overlay.ListRow { return h.buildMarketplaceRows(entries, index) }
	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(build(), overlay.ListPanelOptions{
		Glyph:          "◈",
		Title:          "MCP Marketplace",
		Tagline:        fmt.Sprintf("%s servers · sorted by popularity · Enter install", formatMarketplaceCount(len(catalog))),
		Tabs:           []string{"All", "Installed"},
		Searchable:     true,
		MatchAllTokens: true,
		ShowStatusDot:  true,
		ShowInlineDesc: true,
		SearchHint:     "Search name, id, command, category, or runtime...",
		EmptyMessage:   "No MCP servers match",
		Hints:          "↑/↓ navigate · Enter install/connect · Tab switch · Ctrl+T test · Ctrl+E setup · Ctrl+D remove · Esc close",
		Shortcuts:      map[rune]string{'e': "configure", 'd': "uninstall", 't': "test"},
		ConfirmActions: map[string]string{"uninstall": "remove"},
		OnAction: func(row overlay.ListRow, key string) {
			switch key {
			case "enter", "space":
				if row.Tab == 1 {
					name := strings.TrimPrefix(row.ID, "mcp:")
					h.activateInstalledMarketplaceServer(name, func(text string, isErr bool) {
						panel.SetStatus(text, isErr)
					})
					return
				}
				server, ok := byID[row.ID]
				if !ok {
					return
				}
				if existing, installed := h.installedServerForCatalog(server); installed {
					h.activateInstalledMarketplaceServer(existing, func(text string, isErr bool) {
						panel.SetStatus(text, isErr)
					})
					return
				}
				if mcp.MarketplaceNeedsSettings(server) {
					h.openMarketplaceSetup(marketplaceSetupState{
						server: server,
						values: make(map[string]string),
						mode:   marketplaceSetupInstall,
						returnTo: &marketplacePanelReturn{
							query:      panel.Query(),
							tab:        panel.ActiveTab(),
							selectedID: row.ID,
						},
					}, "", false)
					return
				}
				name, already, err := h.installMarketplaceServer(server, nil)
				if err != nil {
					panel.SetStatus("Install failed: "+err.Error(), true)
					return
				}
				if already {
					h.activateInstalledMarketplaceServer(name, func(text string, isErr bool) {
						panel.SetStatus(text, isErr)
					})
					return
				}
				panel.Reload(build())
				panel.SetStatus("Installed MCP server "+name+" — connecting…", false)
				h.engine.RequestRender()
			case "configure":
				name := ""
				selectedID := row.ID
				if row.Tab == 1 {
					name = strings.TrimPrefix(row.ID, "mcp:")
				} else if server, ok := byID[row.ID]; ok {
					if installed, exists := h.installedServerForCatalog(server); exists {
						name = installed
					} else {
						panel.SetStatus("Install "+server.Name+" before configuring it", true)
						return
					}
				}
				h.openMarketplaceConfigure(name, panel, index, selectedID)
			case "uninstall":
				name := ""
				if row.Tab == 1 {
					name = strings.TrimPrefix(row.ID, "mcp:")
				} else if server, ok := byID[row.ID]; ok {
					name, _ = h.installedServerForCatalog(server)
				}
				if name == "" {
					panel.SetStatus("MCP server is not installed", true)
					return
				}
				if _, ok := h.mcp.Config(name); !ok {
					panel.SetStatus("MCP server is not installed", true)
					return
				}
				if err := h.mcp.RemoveServer(name); err != nil {
					panel.SetStatus("Remove failed: "+err.Error(), true)
					return
				}
				delete(h.marketplaceHealth, name)
				h.syncMCPTools()
				panel.Reload(build())
				panel.SetStatus("Removed MCP server "+name, false)
				h.engine.RequestRender()
			case "test":
				name := ""
				if row.Tab == 1 {
					name = strings.TrimPrefix(row.ID, "mcp:")
				} else if server, ok := byID[row.ID]; ok {
					name, _ = h.installedServerForCatalog(server)
				}
				if name == "" {
					panel.SetStatus("MCP server is not installed", true)
					return
				}
				h.startMarketplaceHealthCheck(name, nil)
			}
		},
		OnCancel: h.dismissOverlay,
	})
	if tab != 0 {
		panel.SetActiveTab(tab)
	}
	if query != "" {
		panel.SetQuery(query)
	}
	if selectedID != "" {
		panel.SelectID(selectedID)
	}
	if status != "" {
		panel.SetStatus(status, false)
	}
	h.showWideCard(panel)
	h.activeMarketplacePanel = panel
	h.activeMarketplaceBuild = build
}

func prepareMarketplaceEntries(catalog []mcp.MarketplaceServer) []marketplaceCatalogEntry {
	entries := make([]marketplaceCatalogEntry, len(catalog))
	for index, server := range catalog {
		entries[index] = marketplaceCatalogEntry{
			server:     server,
			commandKey: mcp.MarketplaceCommandKey(server.Command),
			meta:       marketplaceServerMeta(server),
			hint:       marketplaceServerHint(server),
			searchText: mcp.MarketplaceSearchText(server),
		}
	}
	return entries
}

func marketplaceServerMeta(server mcp.MarketplaceServer) string {
	parts := []string{
		mcp.MarketplaceCategoryLabel(server.Category),
		mcp.MarketplaceRuntimeLabel(mcp.MarketplaceRuntime(server)),
	}
	if pop := mcp.MarketplaceFormatPopularity(server.Popularity); pop != "" {
		parts = append(parts, pop)
	}
	return strings.Join(parts, " · ")
}

func marketplaceServerHint(server mcp.MarketplaceServer) string {
	hint := mcp.MarketplaceCommandKey(server.Command)
	if len(server.Env) > 0 {
		const limit = 4
		names := make([]string, 0, min(len(server.Env), limit)+1)
		for index, variable := range server.Env {
			if index >= limit {
				names = append(names, "…")
				break
			}
			names = append(names, variable.Name)
		}
		hint += " · env: " + strings.Join(names, ", ")
	}
	return hint
}

func (h *Host) buildMarketplaceRows(entries []marketplaceCatalogEntry, index map[string]mcp.MarketplaceServer) []overlay.ListRow {
	servers := h.mcp.List()
	byCommand := make(map[string]mcp.Server, len(servers))
	for _, server := range servers {
		byCommand[mcp.MarketplaceCommandKeyForConfig(server.Config)] = server
	}
	rows := make([]overlay.ListRow, 0, len(entries)+len(servers))
	for _, entry := range entries {
		row := overlay.ListRow{
			ID:          entry.server.ID,
			Tab:         0,
			Name:        entry.server.Name,
			Meta:        entry.meta,
			Description: entry.server.Description,
			Hint:        entry.hint,
			SearchText:  entry.searchText,
		}
		if installed, ok := byCommand[entry.commandKey]; ok {
			row.StateLabel = "installed"
			row.Enabled = true
			switch installed.Status {
			case mcp.StatusConnecting:
				row.Warning = true
			case mcp.StatusError:
				row.Error = true
			}
		}
		rows = append(rows, row)
	}

	installedRows := make([]overlay.ListRow, 0, len(servers))
	for _, server := range servers {
		cfg := server.Config
		name := cfg.Name
		target := mcp.MarketplaceCommandKeyForConfig(cfg)
		scope := string(cfg.Scope)
		if scope == "" {
			scope = "configured"
		}
		row := overlay.ListRow{
			ID:         "mcp:" + name,
			Tab:        1,
			Name:       name,
			Meta:       scope,
			StateLabel: string(server.Status),
			Hint:       target,
		}
		switch server.Status {
		case mcp.StatusConnected:
			row.Enabled = true
		case mcp.StatusConnecting:
			row.Warning = true
		case mcp.StatusError:
			row.Error = true
			row.Description = "Error: " + server.Error
		}
		if entry, ok := h.marketplaceHealth[name]; ok {
			row.StateLabel += " · " + marketplaceHealthBadge(entry)
			switch {
			case entry.checking:
				row.Warning = true
			case entry.result.OK:
				row.Enabled = true
			default:
				row.Error = true
			}
		}
		var search strings.Builder
		search.WriteString(name)
		search.WriteByte(' ')
		search.WriteString(target)
		search.WriteByte(' ')
		search.WriteString(scope)
		search.WriteByte(' ')
		search.WriteString(row.StateLabel)
		if catalogServer, ok := index[mcp.MarketplaceCommandKeyForConfig(cfg)]; ok {
			if row.Description == "" {
				row.Description = catalogServer.Description
			}
			if len(catalogServer.Env) > 0 {
				row.Hint += " · " + marketplaceEnvNames(catalogServer)
			}
			search.WriteByte(' ')
			search.WriteString(mcp.MarketplaceSearchText(catalogServer))
		} else if row.Description == "" {
			row.Description = "Custom MCP server added by you"
		}
		envKeys := make([]string, 0, len(cfg.Env))
		for key := range cfg.Env {
			envKeys = append(envKeys, key)
		}
		sort.Strings(envKeys)
		for _, key := range envKeys {
			search.WriteByte(' ')
			search.WriteString(key)
		}
		row.SearchText = strings.ToLower(search.String())
		installedRows = append(installedRows, row)
	}
	sort.Slice(installedRows, func(i, j int) bool {
		a, b := strings.ToLower(installedRows[i].Name), strings.ToLower(installedRows[j].Name)
		if a != b {
			return a < b
		}
		return installedRows[i].Name < installedRows[j].Name
	})
	return append(rows, installedRows...)
}

func marketplaceEnvNames(server mcp.MarketplaceServer) string {
	names := make([]string, 0, len(server.Env))
	for _, variable := range server.Env {
		names = append(names, variable.Name)
	}
	return "env: " + strings.Join(names, ", ")
}

func (h *Host) openMarketplaceSetup(state marketplaceSetupState, status string, isErr bool) {
	if h.mcp == nil {
		h.addNotice(chat.NoticeWarning, "MCP service unavailable.")
		return
	}
	if state.values == nil {
		state.values = make(map[string]string)
	}
	envByName := make(map[string]mcp.MarketplaceEnvVar, len(state.server.Env))
	for _, variable := range state.server.Env {
		envByName[variable.Name] = variable
	}
	actionLabel := "Install " + state.server.Name
	actionDesc := "Install and connect this MCP server"
	hintVerb := "install"
	if state.mode == marketplaceSetupConfigure {
		actionLabel = "Save " + state.configName
		actionDesc = "Save environment variables and reconnect"
		hintVerb = "save"
	} else {
		setCount := 0
		for _, variable := range state.server.Env {
			if strings.TrimSpace(state.values[variable.Name]) != "" {
				setCount++
			}
		}
		switch {
		case setCount > 0:
			actionDesc = fmt.Sprintf("Install and connect this MCP server (%d environment variable(s) set)", setCount)
		case len(state.server.Env) > 0:
			actionDesc = "Install and connect this MCP server (no environment values set)"
		}
	}
	rows := []overlay.ListRow{{
		ID:          marketplaceSetupActionID,
		Name:        actionLabel,
		Meta:        "Enter",
		Description: actionDesc,
		Hint:        mcp.MarketplaceCommandKey(state.server.Command),
		Enabled:     true,
	}}
	for _, variable := range state.server.Env {
		value := strings.TrimSpace(state.values[variable.Name])
		stateLabel := "not set"
		enabled := false
		if value != "" {
			stateLabel = "set"
			enabled = true
		}
		kind := "value"
		if variable.Secret {
			kind = "secret"
		}
		meta := kind
		if variable.Required {
			meta += " · required"
		}
		desc := strings.TrimSpace(variable.Description)
		if desc == "" {
			desc = "Environment variable " + variable.Name
		}
		rows = append(rows, overlay.ListRow{
			ID:          "env:" + variable.Name,
			Name:        variable.Name,
			Meta:        meta,
			StateLabel:  stateLabel,
			Description: desc,
			Enabled:     enabled,
		})
	}
	panel := overlay.NewListPanel(rows, overlay.ListPanelOptions{
		Glyph:         "⬡",
		Title:         "MCP Setup",
		Tagline:       fmt.Sprintf("%s · %s · %s", state.server.Name, mcp.MarketplaceCategoryLabel(state.server.Category), mcp.MarketplaceRuntimeLabel(mcp.MarketplaceRuntime(state.server))),
		ShowStatusDot: true,
		EmptyMessage:  "No environment variables",
		Hints:         fmt.Sprintf("↑/↓ navigate · Enter edit / %s · Esc back", hintVerb),
		OnAction: func(row overlay.ListRow, _ string) {
			if row.ID == marketplaceSetupActionID {
				h.commitMarketplaceSetup(state)
				return
			}
			name := strings.TrimPrefix(row.ID, "env:")
			variable, ok := envByName[name]
			if !ok {
				return
			}
			h.promptMarketplaceEnv(state, variable)
		},
		OnCancel: func() {
			if state.returnTo != nil {
				h.dismissOverlay()
				h.openMarketplacePanel(state.returnTo.query, state.returnTo.tab, "", state.returnTo.selectedID)
				return
			}
			h.dismissOverlay()
			h.addNotice(chat.NoticeInfo, "Cancelled MCP setup for "+state.server.Name)
		},
	})
	if status != "" {
		panel.SetStatus(status, isErr)
	}
	h.showWideCard(panel)
}

func (h *Host) promptMarketplaceEnv(state marketplaceSetupState, variable mcp.MarketplaceEnvVar) {
	current := state.values[variable.Name]
	label := state.server.Name + " · " + variable.Name
	if variable.Required {
		label += " (required)"
	}
	var prompt tui.Component
	cb := func(value string, ok bool) {
		h.dismissDockedPromptIf(prompt)
		if !ok {
			h.openMarketplaceSetup(state, "", false)
			return
		}
		value = strings.TrimSpace(value)
		if value == "" {
			if variable.Required {
				h.openMarketplaceSetup(state, fmt.Sprintf("Enter a value for %s.", variable.Name), true)
				return
			}
			delete(state.values, variable.Name)
			h.openMarketplaceSetup(state, "Cleared "+variable.Name, false)
			return
		}
		state.values[variable.Name] = value
		h.openMarketplaceSetup(state, "Updated "+variable.Name, false)
	}
	if variable.Secret {
		prompt = overlay.NewSecretPromptWithValue(label, current, cb)
	} else {
		hint := strings.TrimSpace(variable.Description)
		if hint == "" {
			hint = "Enter save · Esc cancel · empty clears"
		} else {
			hint += " · Enter save · Esc cancel"
		}
		prompt = overlay.NewTextPromptWithValue(label, hint, current, cb)
	}
	h.showDockedPrompt(prompt)
}

func (h *Host) commitMarketplaceSetup(state marketplaceSetupState) {
	verb := "install"
	if state.mode == marketplaceSetupConfigure {
		verb = "save"
	}
	for _, variable := range state.server.Env {
		if variable.Required && strings.TrimSpace(state.values[variable.Name]) == "" {
			h.openMarketplaceSetup(state, fmt.Sprintf("Enter a value for %s before you %s.", variable.Name, verb), true)
			return
		}
	}
	h.dismissOverlay()
	if state.mode == marketplaceSetupConfigure {
		if err := h.saveMarketplaceServerConfig(state.configName, state.server, state.values); err != nil {
			h.openMarketplaceSetup(state, "Save failed: "+err.Error(), true)
			return
		}
		if state.returnTo != nil {
			h.openMarketplacePanel(state.returnTo.query, state.returnTo.tab, "Saved MCP server "+state.configName+" — reconnecting…", state.returnTo.selectedID)
		}
		return
	}
	name, already, err := h.installMarketplaceServer(state.server, state.values)
	if err != nil {
		h.openMarketplaceSetup(state, "Install failed: "+err.Error(), true)
		return
	}
	if already {
		if state.returnTo != nil {
			h.openMarketplacePanel(state.returnTo.query, state.returnTo.tab, "MCP server already installed as "+name, state.returnTo.selectedID)
		} else {
			h.addNotice(chat.NoticeInfo, "MCP server already installed as "+name)
		}
		return
	}
	if state.returnTo != nil {
		h.openMarketplacePanel(state.returnTo.query, state.returnTo.tab, "Installed MCP server "+name+" — connecting…", state.returnTo.selectedID)
	}
}

func (h *Host) openMarketplaceConfigure(configName string, panel *overlay.ListPanel, index map[string]mcp.MarketplaceServer, selectedID string) {
	if h.mcp == nil {
		panel.SetStatus("MCP service unavailable", true)
		return
	}
	cfg, ok := h.mcp.Config(configName)
	if !ok {
		panel.SetStatus("MCP server not found: "+configName, true)
		return
	}
	catalogServer, ok := index[mcp.MarketplaceCommandKeyForConfig(cfg)]
	if !ok {
		panel.SetStatus("No marketplace settings for "+configName+" (custom server)", true)
		return
	}
	if !mcp.MarketplaceNeedsSettings(catalogServer) {
		panel.SetStatus(configName+" has no marketplace environment variables", false)
		return
	}
	values := make(map[string]string, len(cfg.Env))
	for key, value := range cfg.Env {
		if value != "" {
			values[key] = value
		}
	}
	h.openMarketplaceSetup(marketplaceSetupState{
		server:     catalogServer,
		values:     values,
		mode:       marketplaceSetupConfigure,
		configName: configName,
		returnTo: &marketplacePanelReturn{
			query:      panel.Query(),
			tab:        panel.ActiveTab(),
			selectedID: selectedID,
		},
	}, "", false)
}

func (h *Host) installMarketplaceServer(server mcp.MarketplaceServer, env map[string]string) (name string, already bool, err error) {
	if h.mcp == nil {
		return "", false, errors.New("MCP service unavailable")
	}
	if existing, installed := h.installedServerForCatalog(server); installed {
		return existing, true, nil
	}
	servers := h.mcp.List()
	taken := make([]string, 0, len(servers))
	for _, srv := range servers {
		taken = append(taken, srv.Config.Name)
	}
	name = mcp.UniqueMarketplaceServerKey(taken, mcp.MarketplaceServerKey(server))
	cfg := mcp.MarketplaceServerConfig(server, env)
	if err := h.mcp.AddServer(name, cfg, mcp.ScopeUser); err != nil {
		return "", false, err
	}
	h.connectMarketplaceMCP(name,
		"Installing MCP server "+name+"…",
		"Installed and connected MCP server %s",
		"Installed MCP server %s, but connection failed: %v")
	return name, false, nil
}

func (h *Host) saveMarketplaceServerConfig(name string, server mcp.MarketplaceServer, values map[string]string) error {
	if h.mcp == nil {
		return errors.New("MCP service unavailable")
	}
	cfg, ok := h.mcp.Config(name)
	if !ok {
		return fmt.Errorf("server not found: %s", name)
	}
	updated := mcp.MarketplaceServerConfig(server, values)
	cfg.Env = updated.Env
	scope := cfg.Scope
	if scope != mcp.ScopeUser && scope != mcp.ScopeProject && scope != mcp.ScopeLocal {
		scope = mcp.ScopeUser
	}
	if err := h.mcp.AddServer(name, cfg, scope); err != nil {
		return err
	}
	delete(h.marketplaceHealth, name)
	h.mcp.Disconnect(name)
	h.connectMarketplaceMCP(name,
		"Updating MCP server "+name+"…",
		"Updated and connected MCP server %s",
		"Updated MCP server %s, but connection failed: %v")
	return nil
}

func (h *Host) activateInstalledMarketplaceServer(name string, setStatus func(string, bool)) {
	if h.mcp == nil {
		if setStatus != nil {
			setStatus("MCP service unavailable", true)
		}
		return
	}
	status := mcp.StatusDisconnected
	found := false
	for _, server := range h.mcp.List() {
		if server.Config.Name == name {
			status = server.Status
			found = true
			break
		}
	}
	if !found {
		if setStatus != nil {
			setStatus("MCP server not found: "+name, true)
		} else {
			h.addNotice(chat.NoticeWarning, "MCP server not found: "+name)
		}
		return
	}
	switch status {
	case mcp.StatusConnected:
		msg := "✓ " + name + " is already installed and connected"
		if setStatus != nil {
			setStatus(msg+" · /mcp to manage", false)
		} else {
			h.addNotice(chat.NoticeInfo, msg)
		}
	case mcp.StatusConnecting:
		msg := "Connecting " + name + "…"
		if setStatus != nil {
			setStatus(msg, false)
		} else {
			h.addNotice(chat.NoticeInfo, msg)
		}
	default:
		if setStatus != nil {
			setStatus("Connecting "+name+"…", false)
		}
		h.connectMarketplaceMCP(name,
			"Connecting MCP server "+name+"…",
			"Connected MCP server %s",
			"MCP connect %s failed: %v")
	}
}

func (h *Host) installedServerForCatalog(server mcp.MarketplaceServer) (string, bool) {
	if h.mcp == nil {
		return "", false
	}
	key := mcp.MarketplaceCommandKey(server.Command)
	for _, srv := range h.mcp.List() {
		if mcp.MarketplaceCommandKeyForConfig(srv.Config) == key {
			return srv.Config.Name, true
		}
	}
	return "", false
}

func (h *Host) connectMarketplaceMCP(name, pendingMsg, successMsg, failureTemplate string) {
	if h.mcp == nil || h.engine == nil {
		return
	}
	notice := h.addNotice(chat.NoticeInfo, pendingMsg)
	finish := func(err error) {
		if err != nil {
			h.updateNotice(notice, chat.NoticeError, fmt.Sprintf(failureTemplate, name, err))
		} else {
			h.syncMCPTools()
			h.updateNotice(notice, chat.NoticeSuccess, fmt.Sprintf(successMsg, name))
		}
		if h.activeMarketplacePanel != nil && h.activeMarketplaceBuild != nil {
			h.activeMarketplacePanel.Reload(h.activeMarketplaceBuild())
			if err != nil {
				h.activeMarketplacePanel.SetStatus(fmt.Sprintf("%s: %v", name, err), true)
			} else {
				h.activeMarketplacePanel.SetStatus("✓ Connected "+name, false)
			}
		}
		h.engine.RequestRender()
	}
	if h.mcpConnectFn != nil {
		finish(h.mcpConnectFn(context.Background(), name))
		return
	}
	serverSet := h.mcp
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := serverSet.Connect(ctx, name)
		h.engine.Update(func() { finish(err) })
	}()
}

func formatMarketplaceCount(count int) string {
	if count < 1000 {
		return strconv.Itoa(count)
	}
	digits := strconv.Itoa(count)
	var b strings.Builder
	first := len(digits) % 3
	if first == 0 {
		first = 3
	}
	b.WriteString(digits[:first])
	for index := first; index < len(digits); index += 3 {
		b.WriteByte(',')
		b.WriteString(digits[index : index+3])
	}
	return b.String()
}
