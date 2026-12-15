package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/llm"
	"github.com/genai-io/san/internal/opencodecompat"
)

// /providers is a command-invoked index of every registered provider and its
// credential state. It is deliberately not a permanent pane: Enter hands off to
// the existing Models picker, which owns connect/login/credential forms.
func (h *Host) handleProvidersCommand(args string) {
	args = strings.TrimSpace(args)
	switch args {
	case "":
		h.openProvidersPanel()
	case "refresh":
		if h.store == nil {
			h.addNotice(chat.NoticeWarning, "Model store unavailable.")
			return
		}
		h.store.Reload()
		h.addNotice(chat.NoticeSuccess, "Provider connections reloaded.")
	case "import":
		h.addNotice(chat.NoticeInfo, "Reading OpenCode providers…")
		go func() {
			result, err := llm.ImportOpenCodeProviders(opencodecompat.ImportOptions{WorkDir: h.cwd})
			h.engine.Update(func() {
				if err != nil {
					h.addNotice(chat.NoticeError, "OpenCode import failed: "+err.Error())
					h.engine.RequestRender()
					return
				}
				h.addNotice(chat.NoticeSuccess, fmt.Sprintf(
					"Imported %d provider(s) · %d already known · %d unsupported",
					len(result.Registered), len(result.Skipped), len(result.Unsupported),
				))
				h.openProvidersPanel()
			})
		}()
	default:
		h.addNotice(chat.NoticeInfo, "Usage: /providers [refresh|import]")
	}
}

func (h *Host) openProvidersPanel() {
	if h.store == nil {
		h.addNotice(chat.NoticeWarning, "Model store unavailable.")
		return
	}
	rows := h.buildProviderRows()
	if len(rows) == 0 {
		h.addNotice(chat.NoticeWarning, "No providers available.")
		return
	}
	connected := 0
	for _, row := range rows {
		if row.Enabled {
			connected++
		}
	}
	tagline := fmt.Sprintf("%d provider(s) · %d connected", len(rows), connected)

	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(rows, overlay.ListPanelOptions{
		Glyph:          "◎",
		Title:          "Providers",
		Tagline:        tagline,
		Searchable:     true,
		ShowStatusDot:  true,
		ShowInlineDesc: true,
		SearchHint:     "Filter providers...",
		EmptyMessage:   "No matching providers",
		Hints:          "↑/↓ navigate · Enter connect · Ctrl+I import OpenCode · Ctrl+R refresh · Ctrl+D disconnect · Esc close",
		Shortcuts: map[rune]string{
			'i': "import",
			'r': "refresh",
			'd': "disconnect",
		},
		ConfirmActions: map[string]string{"disconnect": "disconnect"},
		OnAction: func(row overlay.ListRow, key string) {
			pid := llm.ProviderID(row.ID)
			switch key {
			case "enter":
				h.dismissOverlay()
				h.openModelPickerFocused(pid)
			case "import":
				panel.SetStatus("Reading OpenCode providers…", false)
				go func() {
					result, err := llm.ImportOpenCodeProviders(opencodecompat.ImportOptions{WorkDir: h.cwd})
					h.engine.Update(func() {
						panel.Reload(h.buildProviderRows())
						switch {
						case err != nil:
							panel.SetStatus("OpenCode import failed: "+err.Error(), true)
						default:
							panel.SetStatus(fmt.Sprintf(
								"Imported %d provider(s) · %d already known · %d unsupported",
								len(result.Registered), len(result.Skipped), len(result.Unsupported),
							), false)
						}
						h.refreshStatus()
						h.engine.RequestRender()
					})
				}()
			case "refresh":
				h.store.Reload()
				panel.Reload(h.buildProviderRows())
				panel.SetStatus("Reloaded provider connections.", false)
				h.refreshStatus()
				h.engine.RequestRender()
			case "disconnect":
				auth, ok := h.providerConnectedAuth(pid)
				if !ok {
					panel.SetStatus("Provider is not connected.", true)
					return
				}
				h.disconnectProvider(pid, auth, panel)
			}
		},
		OnCancel: h.dismissOverlay,
	})
	h.showWideCard(panel)
}

func (h *Host) buildProviderRows() []overlay.ListRow {
	llm.EnsureOpenCodeProviders()
	statuses := llm.GetProvidersWithStatus(h.store)
	rows := make([]overlay.ListRow, 0, len(statuses))
	for _, pid := range llm.ProvidersByOrder() {
		methods := statuses[pid]
		if len(methods) == 0 {
			continue
		}
		var names []string
		var envVars []string
		connected := false
		ready := false
		hint := ""
		for _, method := range methods {
			names = append(names, method.Meta.DisplayName)
			for _, envVar := range method.Meta.EnvVars {
				if envVar != "" && !containsString(envVars, envVar) {
					envVars = append(envVars, envVar)
				}
			}
			switch method.Status {
			case llm.StatusConnected:
				connected = true
			case llm.StatusAvailable:
				ready = true
			}
			if hint == "" {
				hint = method.Meta.Hint
			}
		}
		row := overlay.ListRow{
			ID:          string(pid),
			Name:        llm.ProviderDisplayName(pid),
			Meta:        strings.Join(names, " · "),
			StateLabel:  "not configured",
			Description: "No credential configured. Enter to connect.",
		}
		switch {
		case connected:
			row.Enabled = true
			row.StateLabel = "connected"
			row.Description = "Ready to use."
		case ready:
			row.Warning = true
			row.StateLabel = "credential ready"
			row.Description = "Credential found; Enter to connect."
		}
		if hint != "" && !connected {
			row.Description = hint
		} else if len(envVars) > 0 && !connected && !ready {
			row.Description = "Needs " + strings.Join(envVars, " / ") + " · Enter to connect"
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Enabled != rows[j].Enabled {
			return rows[i].Enabled
		}
		pi, pj := providerRowPriority(rows[i].ID), providerRowPriority(rows[j].ID)
		if pi != pj {
			return pi < pj
		}
		if rows[i].Warning != rows[j].Warning {
			return rows[i].Warning
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// providerRowPriority keeps the hosted OpenCode gateways visible at the top
// of provider lists so they can be configured without hunting through hundreds
// of imported models.dev rows.
func providerRowPriority(id string) int {
	switch id {
	case "opencode-go":
		return 0
	case "opencode":
		return 1
	default:
		return 2
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (h *Host) providerConnectedAuth(pid llm.ProviderID) (llm.AuthMethod, bool) {
	if h.store == nil {
		return "", false
	}
	for _, method := range llm.GetProvidersWithStatus(h.store)[pid] {
		if method.Status == llm.StatusConnected {
			return method.Meta.AuthMethod, true
		}
	}
	return "", false
}

func (h *Host) disconnectProvider(pid llm.ProviderID, auth llm.AuthMethod, panel *overlay.ListPanel) {
	go func() {
		_ = llm.Logout(pid, auth)
		_ = h.store.Disconnect(pid)
		_ = h.store.RemoveCachedModels(pid, auth)
		h.engine.Update(func() {
			if h.currentModel != nil && h.currentModel.Provider == pid {
				h.provider = nil
				h.currentModel = nil
				if h.llmConn != nil {
					h.llmConn.SetProvider(nil)
					h.llmConn.SetCurrentModel(nil)
				}
				h.reconfigureAgentTool()
			}
			panel.Reload(h.buildProviderRows())
			panel.SetStatus(fmt.Sprintf("Disconnected %s", llm.ProviderDisplayName(pid)), false)
			h.refreshStatus()
			h.engine.RequestRender()
		})
	}()
}
