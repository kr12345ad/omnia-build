package setting

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/genai-io/san/internal/sandbox"
)

func TestSandboxProfileDefaults(t *testing.T) {
	for _, d := range []*Data{nil, NewData(), {}} {
		p := d.SandboxProfile()
		if p.Mode != sandbox.ModeOff || !p.Network {
			t.Fatalf("default profile = %+v, want off with network on", p)
		}
	}
	if got := New(NewData()).SandboxProfile(); got.Mode != sandbox.ModeOff || !got.Network {
		t.Fatalf("Settings default = %+v", got)
	}
}

func TestSandboxProfileParsing(t *testing.T) {
	off := false
	for _, tc := range []struct {
		settings SandboxSettings
		mode     sandbox.Mode
		network  bool
	}{
		{SandboxSettings{Mode: "read-only"}, sandbox.ModeReadOnly, true},
		{SandboxSettings{Mode: "workspace-write", Network: &off}, sandbox.ModeWorkspaceWrite, false},
		{SandboxSettings{Mode: "nonsense"}, sandbox.ModeOff, true},
	} {
		got := tc.settings.Profile()
		if got.Mode != tc.mode || got.Network != tc.network {
			t.Errorf("%+v => %+v, want %s network=%v", tc.settings, got, tc.mode, tc.network)
		}
	}
}

func TestSandboxMerge(t *testing.T) {
	off, on := false, true
	base := &Data{Sandbox: SandboxSettings{Mode: "workspace-write", Network: &off}}
	if got := mergeSettings(base, NewData()).SandboxProfile(); got.Mode != sandbox.ModeWorkspaceWrite || got.Network {
		t.Fatalf("empty overlay dropped base: %+v", got)
	}
	if got := mergeSettings(NewData(), base).SandboxProfile(); got.Mode != sandbox.ModeWorkspaceWrite || got.Network {
		t.Fatalf("overlay not applied: %+v", got)
	}
	got := mergeSettings(base, &Data{Sandbox: SandboxSettings{Mode: "read-only", Network: &on}})
	if p := got.SandboxProfile(); p.Mode != sandbox.ModeReadOnly || !p.Network {
		t.Fatalf("overlay did not win: %+v", p)
	}
	got = mergeSettings(base, &Data{Sandbox: SandboxSettings{Network: &on}})
	if p := got.SandboxProfile(); p.Mode != sandbox.ModeWorkspaceWrite || !p.Network {
		t.Fatalf("explicit network=true did not override: %+v", p)
	}
}

func TestSandboxCloneAndJSON(t *testing.T) {
	off := false
	base := &Data{Sandbox: SandboxSettings{Mode: "read-only", Network: &off}}
	clone := base.Clone()
	*clone.Sandbox.Network = true
	if *base.Sandbox.Network {
		t.Fatal("clone shares the network pointer")
	}

	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sandbox":{"mode":"read-only","network":false}`) {
		t.Fatalf("sandbox not serialized: %s", raw)
	}
	raw, err = json.Marshal(NewData())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"sandbox"`) {
		t.Fatalf("empty sandbox should be omitted: %s", raw)
	}
}

func TestSaveSandbox(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	off := false
	want := SandboxSettings{Mode: "workspace-write", Network: &off}
	if err := UpdateSandboxAt(want, ScopeUser); err != nil {
		t.Fatal(err)
	}
	saved, err := NewLoader().LoadFile(filepath.Join(home, ".san", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if p := saved.SandboxProfile(); p.Mode != sandbox.ModeWorkspaceWrite || p.Network {
		t.Fatalf("saved = %+v", p)
	}
	controller := New(NewData())
	if err := controller.Reload(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if p := controller.SandboxProfile(); p.Mode != sandbox.ModeWorkspaceWrite || p.Network {
		t.Fatalf("reload = %+v", p)
	}
}
