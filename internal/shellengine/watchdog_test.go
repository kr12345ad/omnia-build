package shellengine

import "testing"

func TestDetectPrompt(t *testing.T) {
	positive := []string{
		"Continue? [y/N] ",
		"Overwrite file? [Y/n]",
		"[yes/no]",
		"Proceed? (y/n): ",
		"Password: ",
		"Enter passphrase for key '/home/user/.ssh/id_rsa': ",
		"[sudo] password for alice: ",
		"Enter PIN: ",
		"Are you sure you want to delete this?",
		"Do you want to continue? [Y/n]",
		"Press any key to continue . . .",
		"line one\n\x1b[33mContinue? [y/N]\x1b[0m ",
		"\x1b[1mPassword:\x1b[0m ",
	}
	for _, text := range positive {
		if got := DetectPrompt(text); got == "" {
			t.Errorf("DetectPrompt(%q) = \"\", want a prompt", text)
		}
	}
	negative := []string{
		"",
		"ok [y/N] done",
		"password: secret",
		"Password: hunter2\n",
		"file saved",
		"100%",
		"done: 3 files",
		"error: permission denied",
	}
	for _, text := range negative {
		if got := DetectPrompt(text); got != "" {
			t.Errorf("DetectPrompt(%q) = %q, want empty", text, got)
		}
	}
}

func TestWatchdogConfigDefaults(t *testing.T) {
	w := NewWatchdog(WatchdogConfig{})
	if w.PromptGrace() != DefaultPromptGrace {
		t.Fatalf("PromptGrace = %v, want %v", w.PromptGrace(), DefaultPromptGrace)
	}
	if w.IdleTimeout() != 0 {
		t.Fatalf("IdleTimeout = %v, want 0", w.IdleTimeout())
	}
	w = NewWatchdog(WatchdogConfig{IdleTimeout: -1, PromptGrace: -1})
	if w.IdleTimeout() != 0 || w.PromptGrace() != 0 {
		t.Fatalf("negative config not disabled: idle=%v grace=%v", w.IdleTimeout(), w.PromptGrace())
	}
}

func TestWatchdogKillNil(t *testing.T) {
	w := NewWatchdog(WatchdogConfig{})
	if err := w.Kill(nil); err != nil {
		t.Fatalf("Kill(nil) = %v", err)
	}
}
