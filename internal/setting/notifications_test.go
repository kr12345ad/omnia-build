package setting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotificationSettingsDefaults(t *testing.T) {
	var n NotificationSettings
	if !n.Enabled() || !n.TurnEndOn() || !n.ApprovalOn() || !n.MissionOn() {
		t.Fatalf("zero NotificationSettings should default every kind on: %+v", n)
	}
	if got := n.ResolvedMinSeconds(); got != DefaultNotifyMinSeconds {
		t.Fatalf("ResolvedMinSeconds() = %d, want %d", got, DefaultNotifyMinSeconds)
	}

	off := false
	n = NotificationSettings{TurnEnd: &off, Approval: &off, Mission: &off, MinSeconds: new(-5)}
	if n.Enabled() {
		t.Fatalf("explicit off should disable every kind: %+v", n)
	}
	if got := n.ResolvedMinSeconds(); got != 0 {
		t.Fatalf("negative threshold should clamp to 0, got %d", got)
	}
	if got := (NotificationSettings{MinSeconds: new(MaxNotifyMinSeconds + 1)}).ResolvedMinSeconds(); got != MaxNotifyMinSeconds {
		t.Fatalf("oversized threshold should clamp to %d, got %d", MaxNotifyMinSeconds, got)
	}
}

func TestNotificationSettingsLayering(t *testing.T) {
	trustHome(t)
	cwd := t.TempDir()
	TrustWorkspaceForSession(cwd)

	off := false
	if err := SaveNotifications(cwd, ScopeUser, NotificationSettings{TurnEnd: &off, MinSeconds: new(90)}); err != nil {
		t.Fatal(err)
	}
	s := New(nil)
	reload := func() NotificationSettings {
		t.Helper()
		if err := s.Reload(cwd); err != nil {
			t.Fatal(err)
		}
		return s.Notifications()
	}

	cfg := reload()
	if cfg.TurnEndOn() || !cfg.ApprovalOn() || !cfg.MissionOn() || cfg.ResolvedMinSeconds() != 90 {
		t.Fatalf("user settings = %+v, want turnEnd off, others on, 90s", cfg)
	}

	// A project file overrides only what it sets; the user's off survives the merge.
	if err := SaveNotifications(cwd, ScopeProject, NotificationSettings{Approval: &off, MinSeconds: new(5)}); err != nil {
		t.Fatal(err)
	}
	cfg = reload()
	if cfg.TurnEndOn() || cfg.ApprovalOn() || !cfg.MissionOn() || cfg.ResolvedMinSeconds() != 5 {
		t.Fatalf("project settings = %+v, want turnEnd off, approval off, mission on, 5s", cfg)
	}

	// The master toggle writes every kind explicitly.
	if err := SaveNotificationsEnabled(cwd, ScopeProject, true); err != nil {
		t.Fatal(err)
	}
	cfg = reload()
	if !cfg.Enabled() || cfg.ResolvedMinSeconds() != 5 {
		t.Fatalf("after enabling = %+v, want all on and 5s kept", cfg)
	}

	// A malformed threshold is rejected before touching disk.
	if err := SaveNotifications(cwd, ScopeUser, NotificationSettings{MinSeconds: new(MaxNotifyMinSeconds + 1)}); err == nil {
		t.Fatal("expected an out-of-range threshold to be rejected")
	}
}

func TestNotificationSettingsRoundTripJSON(t *testing.T) {
	off := false
	data := NewData()
	data.Notifications = NotificationSettings{TurnEnd: &off, MinSeconds: new(45)}
	path := filepath.Join(t.TempDir(), "settings.json")
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back Data
	if err := json.Unmarshal(content, &back); err != nil {
		t.Fatal(err)
	}
	if back.Notifications.TurnEndOn() || back.Notifications.ResolvedMinSeconds() != 45 || !back.Notifications.MissionOn() {
		t.Fatalf("round-trip = %+v", back.Notifications)
	}

	// An untouched block is omitted from the file entirely.
	raw, err = json.Marshal(NewData())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "notifications") {
		t.Fatalf("empty settings should omit notifications: %s", raw)
	}
}

func TestNotificationSettingsCloneIsDeep(t *testing.T) {
	off := false
	orig := NotificationSettings{TurnEnd: &off, MinSeconds: new(10)}
	clone := orig.Clone()
	*clone.TurnEnd = true
	*clone.MinSeconds = 20
	if orig.TurnEndOn() || orig.ResolvedMinSeconds() != 10 {
		t.Fatalf("clone mutation leaked into original: %+v", orig)
	}
}
