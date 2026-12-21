//go:build linux

package sandbox

import (
	"os"
	"os/exec"
)

func platformName() string { return "bubblewrap" }

// platformBackend returns the sandbox helper executable, its display name,
// and why it is unavailable.
func platformBackend() (path, name, reason string) {
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return "", "bubblewrap", "bwrap not found in PATH (install bubblewrap)"
	}
	return path, "bubblewrap", ""
}

func wrapPlatform(profile Profile, workspace string, argv []string) ([]string, bool, string) {
	exe, _, reason := platformBackend()
	if reason != "" {
		return nil, false, reason
	}
	return bwrapArgv(exe, profile, workspace, os.TempDir(), argv), true, ""
}
