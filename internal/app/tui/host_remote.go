package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/app/tui/overlay"
	"github.com/genai-io/san/internal/command"
	"github.com/genai-io/san/internal/infra/log"
	"github.com/genai-io/san/internal/remote"
	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
	"go.uber.org/zap"
)

const defaultRemoteHostPort = 39577

const pairUsage = "Usage:\n" +
	"  /pair                       open the pairing card\n" +
	"  /pair create [name]         host a pairing session and create a XXXXXX-XX code\n" +
	"  /pair join <code>           join a host with XXXXXX-XX or address#XXXXXX-XX\n" +
	"  /pair cancel [code]         cancel an active pairing code\n" +
	"  /pair status                show pairing status\n" +
	"  /pair leave                 leave this computer's remote pairing\n" +
	"  /pair unpair <computer>     remove a paired computer from this host"

type hostRemoteRouter struct {
	host *Host
}

func (r hostRemoteRouter) RemoteComputers() []tool.RemoteComputer {
	if r.host == nil {
		return nil
	}
	var out []tool.RemoteComputer
	seen := make(map[string]bool)
	appendComputer := func(c remote.Computer) {
		key := c.ID + "\x00" + c.Name
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, tool.RemoteComputer{
			ID:       c.ID,
			Name:     c.Name,
			Platform: c.Platform,
			CWD:      c.CWD,
		})
	}
	if r.host.remoteHost != nil {
		for _, c := range r.host.remoteHost.Computers() {
			appendComputer(c)
		}
	}
	if r.host.remoteAgent != nil {
		for _, c := range r.host.remoteAgent.Computers() {
			appendComputer(c)
		}
	}
	return out
}

func (r hostRemoteRouter) RemoteCall(ctx context.Context, computer, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	if r.host == nil {
		return toolresult.ToolResult{}, fmt.Errorf("remote tools unavailable")
	}
	matches := func(c remote.Computer) bool {
		return strings.EqualFold(c.ID, computer) || strings.EqualFold(c.Name, computer)
	}
	if r.host.remoteHost != nil {
		for _, c := range r.host.remoteHost.Computers() {
			if matches(c) {
				return r.host.remoteHost.CallTool(ctx, computer, toolName, params)
			}
		}
	}
	if r.host.remoteAgent != nil {
		for _, c := range r.host.remoteAgent.Computers() {
			if matches(c) {
				return r.host.remoteAgent.CallTool(ctx, computer, toolName, params)
			}
		}
	}
	return toolresult.ToolResult{}, fmt.Errorf("remote computer %q is not connected", computer)
}

func (h *Host) remoteLocalInfo() remote.LocalInfo {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		name = "omnia"
	}
	return remote.LocalInfo{
		Name:         strings.TrimSpace(name),
		Platform:     goruntime.GOOS,
		Architecture: goruntime.GOARCH,
		CWD:          h.cwd,
		Version:      h.runOpts.Version,
	}
}

func (h *Host) remoteHostListenPort() int {
	if h.remoteHostPort == 0 {
		return defaultRemoteHostPort
	}
	if h.remoteHostPort < 0 {
		return 0
	}
	return h.remoteHostPort
}

func (h *Host) ensureRemoteHost() (*remote.Host, error) {
	if h.remoteHost != nil {
		return h.remoteHost, nil
	}
	port := h.remoteHostListenPort()
	opts := remote.HostOptions{
		Info:         h.remoteLocalInfo(),
		Port:         port,
		PairingsFile: remote.DefaultPairingsFile(),
		PairedFile:   remote.DefaultPairedFile(),
		StunServers:  h.remoteStunServers,
		Control:      h.remoteControlHandlers(),
		OnChange: func([]remote.Computer) {
			if h.engine != nil {
				h.engine.Update(func() {
					h.onRemoteComputersChanged("host")
				})
			}
		},
		Log: func(message string) {
			log.Logger().Debug("remote host", zap.String("message", message))
		},
	}
	if _, set := os.LookupEnv("SAN_REMOTE_PORT"); set {
		// Explicit environment override is handled through the flag in serve;
		// the TUI uses its default port for stable reconnects.
	}
	host, err := remote.StartHost(opts)
	if err != nil && port != 0 {
		// A busy default port should not block pairing in a TUI session; fall
		// back to an ephemeral port and report its signaling string.
		opts.Port = 0
		host, err = remote.StartHost(opts)
	}
	if err != nil {
		return nil, err
	}
	h.remoteHost = host
	return host, nil
}

func (h *Host) startRemoteOnStartup() {
	if h.cwd == "" {
		return
	}
	if pairedFileHasEntries(remote.DefaultPairedFile()) {
		if _, err := h.ensureRemoteHost(); err != nil {
			log.Logger().Debug("remote host auto-start failed", zap.Error(err))
		}
	}
	if cfg, err := remote.LoadAgentConfig(remote.DefaultAgentConfigFile()); err == nil && cfg != nil {
		h.startRemoteAgent("", false)
	}
}

func pairedFileHasEntries(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return false
	}
	return len(entries) > 0
}

func (h *Host) startRemoteAgent(pairingInput string, pair bool) {
	h.stopRemoteAgent()
	ctx, cancel := context.WithCancel(context.Background())
	h.remoteAgentCancel = cancel
	agent := remote.NewAgent(remote.AgentOptions{
		Info:        h.remoteLocalInfo(),
		ConfigFile:  remote.DefaultAgentConfigFile(),
		StunServers: h.remoteStunServers,
		Control:     h.remoteControlHandlers(),
		OnChange: func(status remote.AgentStatus) {
			if h.engine != nil {
				h.engine.Update(func() {
					h.onRemoteComputersChanged("agent")
					if status.LastError != "" {
						h.refreshRemotePanelStatus(status.LastError, true)
					}
				})
			}
		},
		Log: func(message string) {
			log.Logger().Debug("remote agent", zap.String("message", message))
		},
	})
	h.remoteAgent = agent
	go func() {
		var err error
		if pair {
			_, err = agent.Pair(ctx, pairingInput)
		} else {
			err = agent.Run(ctx)
		}
		if err != nil && ctx.Err() == nil && h.engine != nil {
			h.engine.Update(func() {
				h.addNotice(chat.NoticeError, "Remote pairing failed: "+err.Error())
				h.refreshRemotePanelStatus(err.Error(), true)
			})
		}
	}()
}

func (h *Host) stopRemoteAgent() {
	if h.remoteAgentCancel != nil {
		h.remoteAgentCancel()
		h.remoteAgentCancel = nil
	}
	if h.remoteAgent != nil {
		_ = h.remoteAgent.Close()
		h.remoteAgent = nil
	}
}

func (h *Host) closeRemote() {
	h.stopRemoteAgent()
	if h.remoteHost != nil {
		_ = h.remoteHost.Close()
		h.remoteHost = nil
	}
}

func (h *Host) remotePeerNames() []string {
	var names []string
	add := func(c remote.Computer) {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = c.ID
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if h.remoteHost != nil {
		for _, c := range h.remoteHost.Computers() {
			add(c)
		}
	}
	if h.remoteAgent != nil {
		for _, c := range h.remoteAgent.Computers() {
			add(c)
		}
	}
	sortStrings(names)
	return names
}

func (h *Host) remotePeerSignature() string {
	return strings.Join(h.remotePeerNames(), "\x00")
}

func (h *Host) onRemoteComputersChanged(_ string) {
	sig := h.remotePeerSignature()
	if sig != h.remotePeerSig {
		names := h.remotePeerNames()
		if h.remotePeerSig != "" || len(names) > 0 {
			if len(names) > 0 {
				h.addNotice(chat.NoticeSuccess, "Remote computers connected: "+strings.Join(names, ", "))
			} else {
				h.addNotice(chat.NoticeInfo, "Remote computers disconnected.")
			}
		}
		h.remotePeerSig = sig
	}
	h.refreshRemotePanel()
	if h.engine != nil {
		h.engine.RequestRender()
	}
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func (h *Host) refreshRemotePanel() {
	if h.activeRemotePanel != nil && h.activeRemoteBuild != nil {
		h.activeRemotePanel.Reload(h.activeRemoteBuild())
	}
}

func (h *Host) refreshRemotePanelStatus(text string, isErr bool) {
	if h.activeRemotePanel != nil {
		h.activeRemotePanel.SetStatus(text, isErr)
	}
}

func (h *Host) handlePairCommand(args string) {
	args = strings.TrimSpace(args)
	if args == "" {
		h.openPairCard("", false)
		return
	}
	tokens, err := command.SplitArguments(args)
	if err != nil || len(tokens) == 0 {
		h.addNotice(chat.NoticeWarning, pairUsage)
		return
	}
	switch strings.ToLower(tokens[0]) {
	case "status", "list", "card":
		h.openPairCard("", false)
	case "create", "host", "code":
		name := strings.Join(tokens[1:], " ")
		if strings.TrimSpace(name) == "" {
			if host, err := os.Hostname(); err == nil {
				name = strings.TrimSpace(host)
			}
		}
		if _, _, err := h.createPairingCode(name); err != nil {
			h.addNotice(chat.NoticeError, "Failed to start pairing host: "+err.Error())
			h.openPairCard("Failed to start pairing host: "+err.Error(), true)
			return
		}
		h.openPairCard("", false)
	case "join", "connect":
		if len(tokens) < 2 {
			h.openJoinPrompt()
			return
		}
		if err := h.joinPairing(tokens[1]); err != nil {
			h.addNotice(chat.NoticeWarning, err.Error())
			h.openPairCard(err.Error(), true)
			return
		}
		h.openPairCard("Pairing with the other computer…", false)
	case "cancel":
		h.cancelPairingCode(strings.Join(tokens[1:], " "))
		h.openPairCard("", false)
	case "leave", "disconnect":
		h.leaveRemotePairing()
		h.openPairCard("", false)
	case "unpair":
		if len(tokens) < 2 {
			h.addNotice(chat.NoticeInfo, "Usage: /pair unpair <computer>")
			return
		}
		if err := h.unpairComputer(strings.Join(tokens[1:], " ")); err != nil {
			h.addNotice(chat.NoticeError, err.Error())
		} else {
			h.addNotice(chat.NoticeSuccess, "Unpaired remote computer "+strings.Join(tokens[1:], " "))
		}
		h.openPairCard("", false)
	case "help", "--help", "-h":
		h.addNotice(chat.NoticeInfo, pairUsage)
	default:
		input := args
		if strings.Contains(input, "#") || remote.NormalizePairingCode(input) != "" {
			if err := h.joinPairing(input); err != nil {
				h.addNotice(chat.NoticeWarning, err.Error())
				h.openPairCard(err.Error(), true)
				return
			}
			h.openPairCard("Pairing with the other computer…", false)
			return
		}
		h.addNotice(chat.NoticeWarning, pairUsage)
	}
}

func (h *Host) createPairingCode(name string) (remote.PairingOffer, string, error) {
	host, err := h.ensureRemoteHost()
	if err != nil {
		return remote.PairingOffer{}, "", err
	}
	return host.CreatePairingCode(name)
}

func (h *Host) cancelPairingCode(code string) {
	if h.remoteHost == nil {
		h.addNotice(chat.NoticeInfo, "No pairing host is running.")
		return
	}
	code = strings.TrimSpace(code)
	if code == "" {
		offers := h.remoteHost.Pairings()
		if len(offers) == 0 {
			h.addNotice(chat.NoticeInfo, "No active pairing codes.")
			return
		}
		code = offers[len(offers)-1].Code
	}
	if h.remoteHost.CancelPairingCode(code) {
		h.addNotice(chat.NoticeSuccess, "Cancelled pairing code "+remote.NormalizePairingCode(code))
	} else {
		h.addNotice(chat.NoticeWarning, "Pairing code not found: "+code)
	}
}

func (h *Host) joinPairing(input string) error {
	input = strings.TrimSpace(input)
	if input == "" {
		return fmt.Errorf("enter a pairing code as XXXXXX-XX")
	}
	if _, _, ok := remote.ParsePairingCode(input); !ok {
		if remote.NormalizePairingCode(input) == "" {
			return fmt.Errorf("That pairing code is not valid. Enter the 8-character code as XXXXXX-XX.")
		}
	}
	h.startRemoteAgent(input, true)
	return nil
}

func (h *Host) leaveRemotePairing() {
	if h.remoteAgent == nil {
		// Still clear a stale saved pairing if present.
		_ = remote.ClearAgentConfig(remote.DefaultAgentConfigFile())
		h.addNotice(chat.NoticeInfo, "This computer has no active remote pairing.")
		return
	}
	h.stopRemoteAgent()
	_ = remote.ClearAgentConfig(remote.DefaultAgentConfigFile())
	h.onRemoteComputersChanged("agent")
	h.addNotice(chat.NoticeSuccess, "Left the remote pairing.")
}

func (h *Host) unpairComputer(query string) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return fmt.Errorf("computer name is required")
	}
	if h.remoteHost != nil {
		for _, c := range h.remoteHost.PairedComputers() {
			if strings.EqualFold(c.ID, query) || strings.EqualFold(c.Name, query) {
				if err := h.remoteHost.Unpair(c.ID); err != nil {
					return err
				}
				h.onRemoteComputersChanged("host")
				return nil
			}
		}
	}
	if h.remoteAgent != nil {
		for _, c := range h.remoteAgent.Computers() {
			if strings.EqualFold(c.ID, query) || strings.EqualFold(c.Name, query) {
				h.leaveRemotePairing()
				return nil
			}
		}
	}
	return fmt.Errorf("remote computer not found: %s", query)
}

func (h *Host) openPairCard(status string, isErr bool) {
	build := func() []overlay.ListRow { return h.buildPairRows() }
	var panel *overlay.ListPanel
	panel = overlay.NewListPanel(build(), overlay.ListPanelOptions{
		Glyph:         "⇄",
		Title:         "Pair Computers",
		Tagline:       "Serverless P2P · WebRTC data channel · Google STUN · codes XXXXXX-XX",
		ShowStatusDot: true,
		EmptyMessage:  "No pairing actions available",
		Hints:         "↑/↓ navigate · Enter select · Esc close",
		OnAction: func(row overlay.ListRow, _ string) {
			if strings.HasPrefix(row.ID, "action:create") {
				name, _ := os.Hostname()
				name = strings.TrimSpace(name)
				if name == "" {
					name = "omnia"
				}
				offer, _, err := h.createPairingCode(name)
				if err != nil {
					panel.SetStatus("Failed to start pairing host: "+err.Error(), true)
					return
				}
				h.openPairCard("Created pairing code "+offer.Code, false)
				return
			}
			if strings.HasPrefix(row.ID, "action:join") {
				h.openJoinPrompt()
				return
			}
			if strings.HasPrefix(row.ID, "action:leave") {
				h.leaveRemotePairing()
				h.openPairCard("", false)
				return
			}
			if strings.HasPrefix(row.ID, "offer:") {
				code := strings.TrimPrefix(row.ID, "offer:")
				if h.remoteHost != nil {
					panel.SetStatus("Pairing string: "+remote.FormatPairingCode(h.remoteHost.URL(), code), false)
				}
				return
			}
			if strings.HasPrefix(row.ID, "paired:") {
				id := strings.TrimPrefix(row.ID, "paired:")
				if h.remoteHost != nil {
					if err := h.remoteHost.Unpair(id); err != nil {
						panel.SetStatus(err.Error(), true)
						return
					}
					panel.Reload(build())
					panel.SetStatus("Unpaired remote computer", false)
					h.onRemoteComputersChanged("host")
				}
			}
		},
		OnCancel: h.dismissOverlay,
	})
	if status != "" {
		panel.SetStatus(status, isErr)
	}
	h.showWideCard(panel)
	h.activeRemotePanel = panel
	h.activeRemoteBuild = build
}

func (h *Host) openJoinPrompt() {
	var prompt *overlay.TextPrompt
	prompt = overlay.NewTextPrompt(
		"Pairing code",
		"XXXXXX-XX or address#XXXXXX-XX · Enter connect · Esc cancel",
		func(value string, ok bool) {
			h.dismissDockedPromptIf(prompt)
			if !ok || strings.TrimSpace(value) == "" {
				h.openPairCard("", false)
				return
			}
			if err := h.joinPairing(value); err != nil {
				h.addNotice(chat.NoticeWarning, err.Error())
				h.openPairCard(err.Error(), true)
				return
			}
			h.openPairCard("Pairing with the other computer…", false)
		},
	)
	h.showDockedPrompt(prompt)
}

func (h *Host) buildPairRows() []overlay.ListRow {
	rows := []overlay.ListRow{
		{
			ID:          "action:join",
			Name:        "Enter pairing code",
			Meta:        "Enter",
			Description: "Enter the XXXXXX-XX code printed by omnia serve on the host; use address#XXXXXX-XX when local discovery is unavailable",
			Enabled:     true,
		},
		{
			ID:          "action:create",
			Name:        "Host: create pairing code",
			Meta:        "Enter",
			Description: "Host a pairing session from this TUI and generate a one-time XXXXXX-XX code (direct WebRTC over Google STUN)",
			Enabled:     true,
		},
	}
	if h.remoteHost != nil {
		offers := h.remoteHost.Pairings()
		for _, offer := range offers {
			remaining := time.Until(time.UnixMilli(offer.ExpiresAt))
			if remaining < 0 {
				remaining = 0
			}
			value := remote.FormatPairingCode(h.remoteHost.URL(), offer.Code)
			rows = append(rows, overlay.ListRow{
				ID:          "offer:" + offer.Code,
				Name:        offer.Code,
				Meta:        fmt.Sprintf("expires in %s", remaining.Round(time.Second)),
				StateLabel:  "active",
				Description: "Enter this code in /pair on the other computer, or paste " + value,
				Hint:        value,
				Enabled:     true,
			})
		}
		if len(offers) == 0 {
			rows = append(rows, overlay.ListRow{
				ID:          "host:listening",
				Name:        "Host listening",
				Meta:        h.remoteHost.URL(),
				Description: "No active pairing code. Choose 'Create pairing code' to generate a new one.",
				StateLabel:  "listening",
				Enabled:     true,
			})
		}
		// Persisted but disconnected computers.
		connected := make(map[string]bool)
		for _, c := range h.remoteHost.Computers() {
			connected[c.ID] = true
		}
		for _, c := range h.remoteHost.PairedComputers() {
			if connected[c.ID] {
				continue
			}
			name := c.Name
			if name == "" {
				name = c.ID
			}
			rows = append(rows, overlay.ListRow{
				ID:          "paired:" + c.ID,
				Name:        name,
				Meta:        strings.TrimSpace(c.Platform + " · " + c.CWD),
				StateLabel:  "offline",
				Description: "Paired computer (offline). Enter to unpair.",
			})
		}
		for _, c := range h.remoteHost.Computers() {
			name := c.Name
			if name == "" {
				name = c.ID
			}
			rows = append(rows, overlay.ListRow{
				ID:          "peer:" + c.ID,
				Name:        name,
				Meta:        strings.TrimSpace(c.Platform + " · " + c.CWD),
				StateLabel:  "connected",
				Description: fmt.Sprintf("Remote tools available: pass computer=%q to Bash, Read, Write, Edit, Patch, LSP, WebFetch, or WebSearch", name),
				Enabled:     true,
			})
		}
	}
	if h.remoteAgent != nil {
		status := h.remoteAgent.Status()
		state := "connecting"
		warning := true
		enabled := false
		if status.Connected {
			state = "connected"
			warning = false
			enabled = true
		}
		description := "This computer is available as a remote tool executor."
		if status.ServerURL != "" {
			description = "Host: " + status.ServerURL + " · " + description
		}
		rows = append(rows, overlay.ListRow{
			ID:          "action:leave",
			Name:        "This computer is paired",
			Meta:        status.ComputerID,
			StateLabel:  state,
			Description: description,
			Hint:        "Enter to leave this remote pairing",
			Enabled:     enabled,
			Warning:     warning,
		})
		for _, c := range h.remoteAgent.Computers() {
			name := c.Name
			if name == "" {
				name = c.ID
			}
			rows = append(rows, overlay.ListRow{
				ID:          "peer:" + c.ID,
				Name:        name,
				Meta:        strings.TrimSpace(c.Platform + " · " + c.CWD),
				StateLabel:  "connected",
				Description: fmt.Sprintf("Remote tools available: pass computer=%q to Bash, Read, Write, Edit, Patch, LSP, WebFetch, or WebSearch", name),
				Enabled:     true,
			})
		}
	}
	return rows
}
