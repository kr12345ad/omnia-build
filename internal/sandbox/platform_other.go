//go:build !darwin && !linux

package sandbox

import "runtime"

func platformName() string { return "" }

func platformBackend() (path, name, reason string) {
	return "", "", "OS-level sandbox is not supported on " + runtime.GOOS
}

func wrapPlatform(Profile, string, []string) ([]string, bool, string) {
	_, _, reason := platformBackend()
	return nil, false, reason
}
