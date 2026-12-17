package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Computer describes a paired remote computer as seen by the other peer.
type Computer struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Architecture string `json:"architecture,omitempty"`
	CWD          string `json:"cwd,omitempty"`
	Version      string `json:"version,omitempty"`
	Connected    bool   `json:"connected"`
}

// LocalInfo describes the local machine advertised during pairing.
type LocalInfo struct {
	Name         string
	Platform     string
	Architecture string
	CWD          string
	Version      string
}

// PairedComputer is a persisted record of a computer paired with a host.
type PairedComputer struct {
	Computer
	Token    string `json:"token"`
	PairedAt int64  `json:"pairedAt"`
}

// AgentConfig is the persisted configuration for a joiner agent.
type AgentConfig struct {
	ServerURL  string `json:"serverUrl"`
	ComputerID string `json:"computerId"`
	Token      string `json:"token"`
	Name       string `json:"name,omitempty"`
}

func sanHomeFile(name string) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		home = "."
	}
	return filepath.Join(home, ".san", name)
}

// DefaultPairingsFile returns ~/.san/pairings.json.
func DefaultPairingsFile() string { return sanHomeFile("pairings.json") }

// DefaultPairedFile returns ~/.san/remote-computers.json.
func DefaultPairedFile() string { return sanHomeFile("remote-computers.json") }

// DefaultAgentConfigFile returns ~/.san/remote-agent.json.
func DefaultAgentConfigFile() string { return sanHomeFile("remote-agent.json") }

// LoadAgentConfig reads the agent config at path. A missing file returns
// (nil, nil); corrupt or unreadable files return an error.
func LoadAgentConfig(path string) (*AgentConfig, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read remote agent config: %w", err)
	}
	var cfg AgentConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse remote agent config %s: %w", path, err)
	}
	return &cfg, nil
}

// SaveAgentConfig atomically writes cfg to path with 0600 permissions,
// creating parent directories with 0700 permissions.
func SaveAgentConfig(path string, cfg AgentConfig) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("remote agent config path is empty")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode remote agent config: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("save remote agent config: %w", err)
	}
	return nil
}

// ClearAgentConfig removes the agent config file. A missing file is not an
// error.
func ClearAgentConfig(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear remote agent config: %w", err)
	}
	return nil
}

func loadPairedFile(path string) ([]PairedComputer, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read paired computers: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var records []PairedComputer
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("parse paired computers %s: %w", path, err)
	}
	return records, nil
}

func savePairedFile(path string, records []PairedComputer) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if records == nil {
		records = []PairedComputer{}
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode paired computers: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return fmt.Errorf("save paired computers: %w", err)
	}
	return nil
}
