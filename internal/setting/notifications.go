package setting

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	// DefaultNotifyMinSeconds is how long a turn must run before its end
	// raises a desktop notification when the terminal is focused.
	DefaultNotifyMinSeconds = 30
	// MaxNotifyMinSeconds bounds the configurable turn threshold.
	MaxNotifyMinSeconds = 3600
)

// NotificationSettings controls native desktop notifications. The kind
// switches are pointers so an explicit "off" at a higher scope survives
// merging over a lower "on" (nil means unset, which resolves to on).
type NotificationSettings struct {
	TurnEnd    *bool `json:"turnEnd,omitempty"`
	Approval   *bool `json:"approval,omitempty"`
	Mission    *bool `json:"mission,omitempty"`
	MinSeconds *int  `json:"minSeconds,omitempty"`
}

// TurnEndOn reports whether finished turns notify. Unset defaults on.
func (n NotificationSettings) TurnEndOn() bool { return n.TurnEnd == nil || *n.TurnEnd }

// ApprovalOn reports whether waiting approvals notify. Unset defaults on.
func (n NotificationSettings) ApprovalOn() bool { return n.Approval == nil || *n.Approval }

// MissionOn reports whether autopilot mission hand-backs notify. Unset
// defaults on.
func (n NotificationSettings) MissionOn() bool { return n.Mission == nil || *n.Mission }

// Enabled reports whether any notification kind is on.
func (n NotificationSettings) Enabled() bool { return n.TurnEndOn() || n.ApprovalOn() || n.MissionOn() }

// ResolvedMinSeconds returns the turn threshold clamped to a usable range.
func (n NotificationSettings) ResolvedMinSeconds() int {
	if n.MinSeconds == nil {
		return DefaultNotifyMinSeconds
	}
	return min(max(*n.MinSeconds, 0), MaxNotifyMinSeconds)
}

// Clone deep-copies the pointer fields so callers can mutate the copy.
func (n NotificationSettings) Clone() NotificationSettings {
	return NotificationSettings{
		TurnEnd:    clonePtr(n.TurnEnd),
		Approval:   clonePtr(n.Approval),
		Mission:    clonePtr(n.Mission),
		MinSeconds: clonePtr(n.MinSeconds),
	}
}

// Notifications returns the live notification settings by value.
func (s *Settings) Notifications() NotificationSettings {
	if s == nil {
		return NotificationSettings{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data == nil {
		return NotificationSettings{}
	}
	return s.data.Notifications.Clone()
}

func mergeNotifications(base, overlay NotificationSettings) NotificationSettings {
	return NotificationSettings{
		TurnEnd:    coalescePtr(overlay.TurnEnd, base.TurnEnd),
		Approval:   coalescePtr(overlay.Approval, base.Approval),
		Mission:    coalescePtr(overlay.Mission, base.Mission),
		MinSeconds: coalescePtr(overlay.MinSeconds, base.MinSeconds),
	}
}

// SaveNotifications writes the fields set in patch at scope without replacing
// the other notification settings.
func SaveNotifications(cwd string, scope Scope, patch NotificationSettings) error {
	if scope != ScopeUser && scope != ScopeProject {
		return fmt.Errorf("invalid settings scope: %q", scope)
	}
	if patch.MinSeconds != nil && (*patch.MinSeconds < 0 || *patch.MinSeconds > MaxNotifyMinSeconds) {
		return fmt.Errorf("notification threshold must be between 0 and %d seconds", MaxNotifyMinSeconds)
	}
	dir := NewLoaderForCwd(cwd).dir(scope)
	if dir == "" {
		return os.ErrNotExist
	}
	return mutateSettingsPath(filepath.Join(dir, "settings.json"), func(d *Data) {
		d.Notifications = mergeNotifications(d.Notifications, patch)
	})
}

// SaveNotificationsEnabled turns every notification kind on or off at scope.
func SaveNotificationsEnabled(cwd string, scope Scope, on bool) error {
	turnEnd, approval, mission := on, on, on
	return SaveNotifications(cwd, scope, NotificationSettings{
		TurnEnd:  &turnEnd,
		Approval: &approval,
		Mission:  &mission,
	})
}
