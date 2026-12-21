package sandbox

// bwrapArgv builds the bubblewrap invocation for argv.
//
// The host root is bound read-only, /dev and /proc are recreated, /tmp becomes
// a private tmpfs, and the caller's temp directory is bound writable when it
// lives outside /tmp. workspace-write adds a writable bind of the workspace.
// Network is unshared only when the profile denies it.
func bwrapArgv(execPath string, profile Profile, workspace, tmpDir string, argv []string) []string {
	args := []string{
		execPath,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		"--die-with-parent",
	}
	if tmpDir != "" && !pathWithin(tmpDir, "/tmp") {
		args = append(args, "--bind", tmpDir, tmpDir)
	}
	if workspace != "" {
		if profile.Mode == ModeWorkspaceWrite {
			args = append(args, "--bind", workspace, workspace)
		} else {
			// Re-expose the workspace after the /tmp tmpfs so a workspace that
			// lives under a temp path still exists (read-only here).
			args = append(args, "--ro-bind", workspace, workspace)
		}
	}
	if !profile.Network {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--")
	return append(args, argv...)
}
