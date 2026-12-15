// Package shellengine provides a persistent, bounded shell execution engine for
// agent tools.
//
// A Pool keeps a small set of warm shells (by default bash or the platform
// shell) alive over pipes so state such as the working directory, exported
// variables, and shell functions survives between commands. Simple read-only
// commands (ls, find, grep, cat, wc, head) are served by native Go fast paths
// without spawning a process. Output is compacted (ANSI and carriage-return
// progress stripped, repeated lines and stack-trace frames folded, and size
// capped) and returned as an exit-code-aware delta. A watchdog kills hung or
// prompting commands by process group, a resource lock table serializes
// mutating commands while allowing concurrent read-only work, and an early
// abort hook can cancel a command on a fatal output pattern.
//
// The package is standalone: callers remain responsible for permission checks,
// approval, and presentation. It depends only on the standard library and
// internal/infra/proc.
package shellengine
