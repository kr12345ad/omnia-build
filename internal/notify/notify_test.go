package notify

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// recorded is one fake command invocation.
type recorded struct {
	name string
	args []string
}

// fakeNotifier wires a Notifier to a recording runner and a fixed PATH lookup.
func fakeNotifier(goos string, found map[string]string) (*Notifier, *[]recorded) {
	var calls []recorded
	n := &Notifier{
		GOOS: goos,
		LookPath: func(file string) (string, error) {
			if path, ok := found[file]; ok {
				return path, nil
			}
			return "", errors.New("executable file not found in $PATH")
		},
		Run: func(name string, args ...string) error {
			calls = append(calls, recorded{name: name, args: slices.Clone(args)})
			return nil
		},
	}
	return n, &calls
}

func TestNotifyDarwinBuildsEscapedAppleScript(t *testing.T) {
	n, calls := fakeNotifier("darwin", nil)
	if err := n.Notify(`Build "done"`, "C:\\tmp\\out\nsecond line"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
	got := (*calls)[0]
	if got.name != "osascript" || len(got.args) != 2 || got.args[0] != "-e" {
		t.Fatalf("command = %+v, want osascript -e <script>", got)
	}
	want := `display notification "C:\\tmp\\out second line" with title "Build \"done\""`
	if got.args[1] != want {
		t.Fatalf("script = %q, want %q", got.args[1], want)
	}
}

func TestNotifyLinuxUsesNotifySendFromPath(t *testing.T) {
	n, calls := fakeNotifier("linux", map[string]string{"notify-send": "/usr/bin/notify-send"})
	if err := n.Notify("Title", "Body with 'quotes' and \"double\""); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
	got := (*calls)[0]
	if got.name != "/usr/bin/notify-send" {
		t.Fatalf("name = %q, want resolved notify-send path", got.name)
	}
	if want := []string{"Title", `Body with 'quotes' and "double"`}; !slices.Equal(got.args, want) {
		t.Fatalf("args = %q, want %q", got.args, want)
	}
}

func TestNotifyLinuxWithoutNotifySendIsUnsupported(t *testing.T) {
	n, calls := fakeNotifier("linux", nil)
	err := n.Notify("Title", "Body")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("ran %d commands without a backend", len(*calls))
	}
}

func TestNotifyWindowsBuildsPowerShellBalloon(t *testing.T) {
	n, calls := fakeNotifier("windows", map[string]string{"powershell": `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`})
	if err := n.Notify("It's done", "line1\nline2"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(*calls))
	}
	got := (*calls)[0]
	if !strings.HasSuffix(got.name, "powershell.exe") || !slices.Contains(got.args, "-Command") {
		t.Fatalf("command = %+v, want powershell -Command <script>", got)
	}
	script := got.args[len(got.args)-1]
	for _, want := range []string{"System.Windows.Forms.NotifyIcon", "ShowBalloonTip", "'It''s done'", "'line1 line2'", "$icon.Dispose()"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script %q missing %q", script, want)
		}
	}
}

func TestNotifyWindowsWithoutPowerShellIsUnsupported(t *testing.T) {
	n, _ := fakeNotifier("windows", nil)
	if err := n.Notify("Title", "Body"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestNotifyUnsupportedPlatform(t *testing.T) {
	n, _ := fakeNotifier("plan9", nil)
	if err := n.Notify("Title", "Body"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestNotifyPropagatesRunnerError(t *testing.T) {
	boom := errors.New("boom")
	n := &Notifier{GOOS: "darwin", Run: func(string, ...string) error { return boom }}
	if err := n.Notify("Title", "Body"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestDisabledReadsNoNotify(t *testing.T) {
	cases := map[string]bool{
		"":      false,
		"0":     false,
		"false": false,
		"off":   false,
		"1":     true,
		"true":  true,
		"YES":   true,
		"on":    true,
	}
	for value, want := range cases {
		t.Setenv("NO_NOTIFY", value)
		if got := Disabled(); got != want {
			t.Errorf("NO_NOTIFY=%q: Disabled() = %t, want %t", value, got, want)
		}
	}
}
