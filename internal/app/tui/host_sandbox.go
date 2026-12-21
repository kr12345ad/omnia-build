package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/genai-io/san/internal/app/tui/chat"
	"github.com/genai-io/san/internal/sandbox"
	"github.com/genai-io/san/internal/setting"
)

// sandboxProfile is the shell sandbox currently configured for this session.
func (h *Host) sandboxProfile() sandbox.Profile {
	if h.settings == nil {
		return sandbox.Profile{}
	}
	return h.settings.SandboxProfile()
}

// sandboxToolContext threads the sandbox profile into worker tool calls, which
// build their own tool context instead of going through runtime.BuildParams.
func (h *Host) sandboxToolContext(ctx context.Context, _ string) context.Context {
	return sandbox.WithProfile(ctx, h.sandboxProfile())
}

// handleSandboxCommand reads or updates the OS sandbox applied to local shell
// commands. Changes persist to the user settings file, then reload the live
// settings handle so the next shell call sees them.
func (h *Host) handleSandboxCommand(args string) {
	if h.settings == nil {
		h.addNotice(chat.NoticeWarning, "Settings are unavailable; cannot configure the sandbox.")
		return
	}
	profile := h.settings.SandboxProfile()
	fields := strings.Fields(strings.ToLower(args))
	changed := false

	switch len(fields) {
	case 0:
	case 1:
		switch fields[0] {
		case "status":
		case "help":
			h.sandboxUsage()
			return
		default:
			mode, err := sandbox.ParseMode(fields[0])
			if err != nil {
				h.sandboxUsage()
				return
			}
			profile.Mode = mode
			changed = true
		}
	case 2:
		if fields[0] != "network" {
			h.sandboxUsage()
			return
		}
		switch fields[1] {
		case "on":
			profile.Network = true
			changed = true
		case "off":
			profile.Network = false
			changed = true
		default:
			h.sandboxUsage()
			return
		}
	default:
		h.sandboxUsage()
		return
	}

	if changed {
		if err := setting.UpdateSandboxAt(setting.SandboxSettingsFor(profile), setting.ScopeUser); err != nil {
			h.addNotice(chat.NoticeError, "Failed to save sandbox settings: "+err.Error())
			return
		}
		if err := h.settings.Reload(h.cwd); err != nil {
			h.addNotice(chat.NoticeError, "Sandbox saved but settings reload failed: "+err.Error())
			return
		}
		// A project-scope file can override the user value we just wrote.
		profile = h.settings.SandboxProfile()
		h.addNotice(chat.NoticeSuccess, "Sandbox updated: "+h.sandboxStatus(profile))
	} else {
		h.addNotice(chat.NoticeInfo, "Sandbox: "+h.sandboxStatus(profile))
	}

	if profile.Enabled() {
		if err := sandbox.Check(profile); err != nil {
			h.addNotice(chat.NoticeWarning, fmt.Sprintf(
				"Sandbox %s is unavailable on this machine: %v. Shell commands will be refused until you install the backend or run /sandbox off.",
				profile.Mode, err))
		}
	}
}

// sandboxStatus summarizes the active profile and backend.
func (h *Host) sandboxStatus(profile sandbox.Profile) string {
	backend := sandbox.Platform()
	if backend == "" {
		backend = "no OS backend"
	}
	return profile.String() + " · " + backend
}

func (h *Host) sandboxUsage() {
	h.addNotice(chat.NoticeInfo, "Usage: /sandbox [off|read-only|workspace-write] [network on|off]\n"+
		"With no arguments it shows the current confinement. Changes are saved to ~/.san/settings.json.")
}
