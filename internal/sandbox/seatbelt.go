package sandbox

import (
	"fmt"
	"strings"
)

// seatbeltProfile renders the SBPL profile passed to sandbox-exec -p.
//
// Reads, execution and everything else stay allowed by default. File writes
// are denied and then re-allowed for device sinks and scratch directories; a
// workspace-write profile adds the workspace. Network is denied only when the
// profile asks for it.
func seatbeltProfile(profile Profile, workspace string) string {
	var paths []string
	paths = append(paths, tempPaths()...)
	if profile.Mode == ModeWorkspaceWrite && strings.TrimSpace(workspace) != "" {
		paths = append(paths, workspace)
	}

	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(allow default)\n")
	b.WriteString("(deny file-write*)\n")
	b.WriteString("(allow file-write*\n")
	for _, path := range canonicalPaths(paths) {
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplString(path))
	}
	for _, dev := range []string{"/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd"} {
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplString(dev))
	}
	b.WriteString(")\n")
	if !profile.Network {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}

// seatbeltArgv builds the sandbox-exec invocation for argv.
func seatbeltArgv(execPath string, profile Profile, workspace string, argv []string) []string {
	args := make([]string, 0, len(argv)+3)
	args = append(args, execPath, "-p", seatbeltProfile(profile, workspace))
	return append(args, argv...)
}

// sbplString quotes s as an SBPL string literal.
func sbplString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}
