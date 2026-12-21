package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/genai-io/san/internal/core"
	"github.com/genai-io/san/internal/notify"
	"github.com/genai-io/san/internal/setting"
	"github.com/genai-io/tui-go/term"
)

// Notifier is the desktop-notification surface the host depends on.
// notify.Notifier implements it; tests substitute a recording fake.
type Notifier interface {
	Notify(title, body string) error
}

// notifyKind identifies a notification source so bursts can be debounced
// independently.
type notifyKind string

const (
	notifyTurnEnd  notifyKind = "turnEnd"
	notifyApproval notifyKind = "approval"
	notifyMission  notifyKind = "mission"
)

const (
	// notifyCooldown is the floor between two notifications of the same kind:
	// queued approvals or back-to-back autopilot turns should not ring the
	// desktop once per event.
	notifyCooldown = 5 * time.Second
	// notifyBodyLimit keeps a banner body short enough to read.
	notifyBodyLimit = 160
)

// notificationsAllowed reports whether this process may raise desktop
// notifications at all. NO_NOTIFY wins, and a headless terminal (tests,
// scripted runs) is never a place a human is watching. Print mode never
// constructs this host, so it can never notify.
func notificationsAllowed(t term.Terminal) bool {
	if notify.Disabled() {
		return false
	}
	if t == nil {
		return true
	}
	_, headless := t.(*term.Headless)
	return !headless
}

// hostNotifier picks the notifier for a host: an injected one (tests), the
// platform notifier when notifications are allowed, or none.
func hostNotifier(opts Options) Notifier {
	if opts.Notifier != nil {
		return opts.Notifier
	}
	if !notificationsAllowed(opts.Terminal) {
		return nil
	}
	return notify.New()
}

func (h *Host) notificationConfig() setting.NotificationSettings {
	if h.settings == nil {
		return setting.NotificationSettings{}
	}
	return h.settings.Notifications()
}

func (h *Host) notificationEnabled(kind notifyKind) bool {
	if h.notifier == nil {
		return false
	}
	cfg := h.notificationConfig()
	switch kind {
	case notifyTurnEnd:
		return cfg.TurnEndOn()
	case notifyApproval:
		return cfg.ApprovalOn()
	case notifyMission:
		return cfg.MissionOn()
	}
	return false
}

// sendNotification delivers one best-effort desktop notification in the
// background. The UI goroutine only records the debounce timestamp; the
// platform command runs on its own goroutine and its error is ignored by
// design, so a missing or failing backend never blocks the agent.
func (h *Host) sendNotification(kind notifyKind, title, body string) {
	if !h.notificationEnabled(kind) {
		return
	}
	now := time.Now()
	if last, ok := h.lastNotifyAt[kind]; ok && now.Sub(last) < notifyCooldown {
		return
	}
	if h.lastNotifyAt == nil {
		h.lastNotifyAt = make(map[notifyKind]time.Time)
	}
	h.lastNotifyAt[kind] = now
	n := h.notifier
	go func() { _ = n.Notify(title, body) }()
}

// markNotified debounces another kind as if it had just fired. A mission
// hand-back is the turn's outcome, so the turn notification should not ring
// again right behind it.
func (h *Host) markNotified(kind notifyKind) {
	if h.lastNotifyAt == nil {
		h.lastNotifyAt = make(map[notifyKind]time.Time)
	}
	h.lastNotifyAt[kind] = time.Now()
}

// turnEndNotification reports a finished turn when it ran past the configured
// threshold, or whenever the terminal was unfocused. Canceled turns and turns
// that autopilot or the queue continue never reach it.
func (h *Host) turnEndNotification(stopErr error, result core.Result) {
	started := h.turnStartedAt
	h.turnStartedAt = time.Time{}
	if started.IsZero() {
		return
	}
	if errors.Is(stopErr, context.Canceled) || result.StopReason == core.StopCanceled {
		return
	}
	elapsed := time.Since(started)
	if h.unfocusedSince.IsZero() && elapsed < time.Duration(h.notificationConfig().ResolvedMinSeconds())*time.Second {
		return
	}
	title := "Omnia Build · turn finished"
	body := fmt.Sprintf("The turn finished in %s.", roundedDuration(elapsed))
	if stopErr != nil {
		title = "Omnia Build · turn failed"
		body = fmt.Sprintf("The turn failed after %s: %s", roundedDuration(elapsed), stopErr.Error())
	} else if result.StopReason == core.StopError {
		title = "Omnia Build · turn failed"
		detail := strings.TrimSpace(result.StopDetail)
		if detail == "" {
			detail = "the model call failed"
		}
		body = fmt.Sprintf("The turn failed after %s: %s", roundedDuration(elapsed), detail)
	}
	h.sendNotification(notifyTurnEnd, title, clipNotification(body))
}

// approvalNotification reports a permission prompt that is waiting for a human.
func (h *Host) approvalNotification(toolName, description string) {
	what := strings.TrimSpace(toolName)
	if desc := strings.TrimSpace(description); desc != "" {
		if what == "" {
			what = desc
		} else {
			what += ": " + desc
		}
	}
	if what == "" {
		what = "A tool call"
	}
	h.sendNotification(notifyApproval, "Omnia Build · approval needed", clipNotification(what+" is waiting for approval."))
}

// missionNotification reports an autopilot mission finishing or handing back.
func (h *Host) missionNotification(state setting.MissionState, detail string) {
	title := "Omnia Build · mission paused"
	if state == setting.MissionDone {
		title = "Omnia Build · mission complete"
	}
	body := strings.TrimSpace(h.autoPilot.Mission)
	if body == "" {
		body = "Autopilot handed control back."
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		body += " · " + detail
	}
	h.sendNotification(notifyMission, title, clipNotification(body))
	h.markNotified(notifyTurnEnd)
}

// roundedDuration renders an elapsed time without sub-second noise.
func roundedDuration(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

// clipNotification trims a banner body to a readable length.
func clipNotification(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= notifyBodyLimit {
		return s
	}
	return string(runes[:notifyBodyLimit-1]) + "…"
}
