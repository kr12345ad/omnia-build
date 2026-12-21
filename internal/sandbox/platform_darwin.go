//go:build darwin

package sandbox

import "os/exec"

func platformName() string { return "seatbelt" }

// platformBackend returns the sandbox helper executable, its display name,
// and why it is unavailable.
func platformBackend() (path, name, reason string) {
	path, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return "", "seatbelt", "sandbox-exec not found in PATH"
	}
	return path, "seatbelt", ""
}

func wrapPlatform(profile Profile, workspace string, argv []string) ([]string, bool, string) {
	exe, _, reason := platformBackend()
	if reason != "" {
		return nil, false, reason
	}
	return seatbeltArgv(exe, profile, workspace, argv), true, ""
}
