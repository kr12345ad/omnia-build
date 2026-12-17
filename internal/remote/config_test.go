package remote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultFilePaths(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no user home dir")
	}
	san := filepath.Join(home, ".san")
	if got, want := DefaultPairingsFile(), filepath.Join(san, "pairings.json"); got != want {
		t.Fatalf("DefaultPairingsFile = %q, want %q", got, want)
	}
	if got, want := DefaultPairedFile(), filepath.Join(san, "remote-computers.json"); got != want {
		t.Fatalf("DefaultPairedFile = %q, want %q", got, want)
	}
	if got, want := DefaultAgentConfigFile(), filepath.Join(san, "remote-agent.json"); got != want {
		t.Fatalf("DefaultAgentConfigFile = %q, want %q", got, want)
	}
}

func TestAgentConfigSaveLoadClear(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "remote-agent.json")

	cfg, err := LoadAgentConfig(path)
	if err != nil || cfg != nil {
		t.Fatalf("LoadAgentConfig(missing) = (%+v, %v), want (nil, nil)", cfg, err)
	}

	want := AgentConfig{
		ServerURL:  "http://192.168.1.5:8080",
		ComputerID: "remote-abc123",
		Token:      "secret-token",
		Name:       "my-agent",
	}
	if err := SaveAgentConfig(path, want); err != nil {
		t.Fatalf("SaveAgentConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("agent config perm = %o, want 600", perm)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("agent config dir perm = %o, want 700", perm)
	}
	got, err := LoadAgentConfig(path)
	if err != nil {
		t.Fatalf("LoadAgentConfig: %v", err)
	}
	if got == nil || *got != want {
		t.Fatalf("LoadAgentConfig = %+v, want %+v", got, want)
	}

	// Overwrite keeps 0600.
	want.Name = "renamed"
	if err := SaveAgentConfig(path, want); err != nil {
		t.Fatalf("SaveAgentConfig overwrite: %v", err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("overwritten agent config perm = %o, want 600", perm)
	}
	got, err = LoadAgentConfig(path)
	if err != nil || got == nil || *got != want {
		t.Fatalf("LoadAgentConfig after overwrite = (%+v, %v)", got, err)
	}

	if err := ClearAgentConfig(path); err != nil {
		t.Fatalf("ClearAgentConfig: %v", err)
	}
	if cfg, err := LoadAgentConfig(path); err != nil || cfg != nil {
		t.Fatalf("LoadAgentConfig after clear = (%+v, %v)", cfg, err)
	}
	if err := ClearAgentConfig(path); err != nil {
		t.Fatalf("ClearAgentConfig missing: %v", err)
	}
}

func TestLoadAgentConfigCorruptAndUnreadable(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "remote-agent.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadAgentConfig(corrupt); err == nil || cfg != nil {
		t.Fatalf("LoadAgentConfig(corrupt) = (%+v, %v), want error", cfg, err)
	}

	// A directory at the config path is unreadable as a file.
	unreadable := filepath.Join(dir, "as-dir")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadAgentConfig(unreadable); err == nil || cfg != nil {
		t.Fatalf("LoadAgentConfig(dir) = (%+v, %v), want error", cfg, err)
	}

	// SaveAgentConfig rejects empty paths.
	if err := SaveAgentConfig("", AgentConfig{}); err == nil {
		t.Fatal("SaveAgentConfig(empty path) succeeded")
	}
}

func TestCorruptAgentConfigIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "remote-agent.json")
	original := "{definitely corrupt"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := NewAgent(AgentOptions{
		Info:        LocalInfo{Name: "agent"},
		ConfigFile:  path,
		StunServers: []string{},
	})
	defer agent.Close()
	if _, err := agent.Pair(t.Context(), "127.0.0.1:1#ABCDEF-GH"); err == nil {
		t.Fatal("Pair succeeded with corrupt existing config")
	}
	if err := agent.Run(t.Context()); err == nil {
		t.Fatal("Run succeeded with corrupt config")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("corrupt config was overwritten: %q", string(data))
	}
}

func TestPairedFileCorruptErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "remote-computers.json")
	if err := os.WriteFile(path, []byte("[broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := StartHost(HostOptions{
		Bind:          "127.0.0.1",
		DiscoveryPort: -1,
		PairedFile:    path,
		StunServers:   []string{},
	}); err == nil || !strings.Contains(err.Error(), "paired computers") {
		t.Fatalf("StartHost with corrupt paired file = %v, want parse error", err)
	}
}

func TestSavePairedFileRoundTripAndPerms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "remote-computers.json")
	records := []PairedComputer{{
		Computer: Computer{ID: "remote-1", Name: "peer", Platform: "linux", Architecture: "amd64", CWD: "/tmp", Version: "1.0", Connected: true},
		Token:    "tok",
		PairedAt: 123456789,
	}}
	if err := savePairedFile(path, records); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("paired file perm = %o, want 600", perm)
	}
	loaded, err := loadPairedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ID != "remote-1" || loaded[0].Token != "tok" || loaded[0].PairedAt != 123456789 {
		t.Fatalf("loaded = %+v", loaded)
	}
}
