package setting

import (
	"testing"
)

func TestNextWithBypass_Disabled(t *testing.T) {
	cycle := []OperationMode{ModeNormal, ModeAutoAccept, ModeAutoPilot, ModeNormal}
	for i := 0; i < len(cycle)-1; i++ {
		got := cycle[i].NextWithBypass(false)
		if got != cycle[i+1] {
			t.Errorf("NextWithBypass(false): from %d, got %d, want %d", cycle[i], got, cycle[i+1])
		}
	}
	if got := ModeUltrawork.NextWithBypass(false); got != ModeNormal {
		t.Errorf("NextWithBypass(false) from Ultrawork: got %d, want %d", got, ModeNormal)
	}
}

func TestNextWithBypass_Enabled(t *testing.T) {
	cycle := []OperationMode{ModeNormal, ModeAutoAccept, ModeAutoPilot, ModeBypassPermissions, ModeUltrawork, ModeNormal}
	for i := 0; i < len(cycle)-1; i++ {
		got := cycle[i].NextWithBypass(true)
		if got != cycle[i+1] {
			t.Errorf("NextWithBypass(true): from %d, got %d, want %d", cycle[i], got, cycle[i+1])
		}
	}
	if got := ModeBypassPermissions.NextWithBypass(true); got != ModeUltrawork {
		t.Errorf("YOLO should cycle into Ultrawork, got %d", got)
	}
}

func TestNextWithBypass_UnknownMode(t *testing.T) {
	unknown := OperationMode(99)
	if got := unknown.NextWithBypass(false); got != ModeNormal {
		t.Errorf("NextWithBypass(false) from unknown: got %d, want %d", got, ModeNormal)
	}
	if got := unknown.NextWithBypass(true); got != ModeNormal {
		t.Errorf("NextWithBypass(true) from unknown: got %d, want %d", got, ModeNormal)
	}
}

func TestNext_StillWorks(t *testing.T) {
	cycle := []OperationMode{ModeNormal, ModeAutoAccept, ModeAutoPilot, ModeNormal}
	for i := 0; i < len(cycle)-1; i++ {
		got := cycle[i].Next()
		if got != cycle[i+1] {
			t.Errorf("Next(): from %d, got %d, want %d", cycle[i], got, cycle[i+1])
		}
	}
}

func TestNext_BypassReturnsNormal(t *testing.T) {
	got := ModeBypassPermissions.Next()
	if got != ModeNormal {
		t.Errorf("Next() from ModeBypassPermissions: got %d, want %d", got, ModeNormal)
	}
	if ModeUltrawork.Next() != ModeNormal {
		t.Errorf("Next() from ModeUltrawork = %v, want Normal", ModeUltrawork.Next())
	}
}

func TestOperationModePersistenceNames(t *testing.T) {
	tests := []struct {
		mode OperationMode
		name string
	}{
		{ModeNormal, "normal"},
		{ModeAutoAccept, "auto-accept"},
		{ModeAutoPilot, "auto-pilot"},
		{ModeBypassPermissions, "bypass"},
		{ModeUltrawork, "ultrawork"},
		{ModeDontAsk, "dont-ask"},
		{ModeReadOnly, "read-only"},
	}
	for _, tt := range tests {
		if got := tt.mode.PersistenceName(); got != tt.name {
			t.Errorf("%v.PersistenceName() = %q, want %q", tt.mode, got, tt.name)
		}
		if got := OperationModeFromString(tt.name); got != tt.mode {
			t.Errorf("OperationModeFromString(%q) = %v, want %v", tt.name, got, tt.mode)
		}
	}
}

func TestAutoPilot_StringAndFromString(t *testing.T) {
	if got := ModeAutoPilot.String(); got != "autopilot" {
		t.Errorf("ModeAutoPilot.String() = %q, want %q", got, "autopilot")
	}
	for _, s := range []string{"autoPilot", "auto-pilot", "autopilot", "pilot"} {
		if got := OperationModeFromString(s); got != ModeAutoPilot {
			t.Errorf("OperationModeFromString(%q) = %d, want %d", s, got, ModeAutoPilot)
		}
	}
}

func TestUltraworkStringAndFromString(t *testing.T) {
	if got := ModeUltrawork.String(); got != "ultrawork" {
		t.Errorf("ModeUltrawork.String() = %q, want ultrawork", got)
	}
	for _, s := range []string{"ultrawork", "ultra-work", "ultra"} {
		if got := OperationModeFromString(s); got != ModeUltrawork {
			t.Errorf("OperationModeFromString(%q) = %v, want Ultrawork", s, got)
		}
	}
}
