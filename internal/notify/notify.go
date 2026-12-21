// Package notify sends best-effort native desktop notifications for
// long-running agent work.
//
// Every platform backend is optional: when the platform or its notification
// command is unavailable, Notify returns ErrUnsupported and callers ignore it.
// Notification policy (when a turn, approval or mission is worth a ping)
// belongs to the caller, not here.
package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ErrUnsupported reports that this platform, or its notification command, has
// no usable desktop notification backend. It is a normal best-effort outcome,
// not a failure callers need to surface.
var ErrUnsupported = errors.New("desktop notifications are not supported")

// commandTimeout bounds one notification command so a stuck desktop helper
// can never hold the caller's goroutine forever.
const commandTimeout = 15 * time.Second

// Runner executes one notification command. Tests substitute a fake that
// records the command instead of running it.
type Runner func(name string, args ...string) error

// Notifier sends native desktop notifications through the current platform's
// backend. Its fields are seams for tests: zero values fall back to the real
// runtime platform, exec.LookPath and exec.Command.
type Notifier struct {
	GOOS     string
	LookPath func(file string) (string, error)
	Run      Runner
}

// New returns a Notifier for the current platform.
func New() *Notifier {
	return &Notifier{
		GOOS:     runtime.GOOS,
		LookPath: exec.LookPath,
		Run:      runCommand,
	}
}

// Notify sends a desktop notification through the default notifier.
func Notify(title, body string) error {
	return New().Notify(title, body)
}

// Notify sends one desktop notification. It returns ErrUnsupported (wrapped
// with the reason) when the platform has no backend, and the command's error
// when the backend fails; callers treat both as best effort.
func (n *Notifier) Notify(title, body string) error {
	goos := n.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	lookPath := n.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	run := n.Run
	if run == nil {
		run = runCommand
	}

	switch goos {
	case "darwin":
		// AppleScript is always present on macOS; display notification is
		// delivered by Notification Center.
		return run("osascript", "-e", appleScriptNotification(title, body))
	case "linux":
		path, err := lookPath("notify-send")
		if err != nil {
			return fmt.Errorf("%w: notify-send not found in PATH", ErrUnsupported)
		}
		return run(path, title, body)
	case "windows":
		path, err := lookPath("powershell")
		if err != nil {
			return fmt.Errorf("%w: powershell not found in PATH", ErrUnsupported)
		}
		return run(path, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", powerShellNotification(title, body))
	default:
		return fmt.Errorf("%w: %s", ErrUnsupported, goos)
	}
}

// Disabled reports whether NO_NOTIFY explicitly turns desktop notifications
// off. Values 1/true/yes/on disable them; unset, 0, false, no and off keep
// them enabled.
func Disabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NO_NOTIFY"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// appleScriptNotification builds the osascript expression for one banner.
func appleScriptNotification(title, body string) string {
	return "display notification " + appleScriptString(body) + " with title " + appleScriptString(title)
}

// appleScriptString quotes s as an AppleScript string literal. AppleScript
// only needs backslash and double quote escaped; line breaks are flattened
// because a banner is a single line.
func appleScriptString(s string) string {
	s = flattenLines(s)
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// powerShellNotification builds the NotifyIcon balloon fallback used on
// Windows. It is deliberately toast-free (no WinRT app identity needed) and
// disposes the icon after the balloon has had time to show.
func powerShellNotification(title, body string) string {
	return strings.Join([]string{
		"Add-Type -AssemblyName System.Windows.Forms",
		"Add-Type -AssemblyName System.Drawing",
		"$icon = New-Object System.Windows.Forms.NotifyIcon",
		"$icon.Icon = [System.Drawing.SystemIcons]::Information",
		"$icon.Visible = $true",
		"$icon.ShowBalloonTip(5000, " + powerShellString(title) + ", " + powerShellString(body) + ", [System.Windows.Forms.ToolTipIcon]::Info)",
		"Start-Sleep -Seconds 5",
		"$icon.Dispose()",
	}, "; ")
}

// powerShellString quotes s as a PowerShell single-quoted literal; a quote is
// escaped by doubling it.
func powerShellString(s string) string {
	return "'" + strings.ReplaceAll(flattenLines(s), "'", "''") + "'"
}

// flattenLines turns every line break into a space so a multi-line error
// message stays one banner line.
func flattenLines(s string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// runCommand is the real Runner: it executes the command with a timeout.
func runCommand(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return fmt.Errorf("%s: %w", name, err)
}
