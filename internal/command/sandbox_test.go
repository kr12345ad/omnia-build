package command

import "testing"

func TestSandboxCommandRegistered(t *testing.T) {
	r := NewRegistry(Options{})
	if _, ok := r.Get("sandbox"); !ok {
		t.Fatal("sandbox command is not registered")
	}
	for _, want := range []string{"sandbox off", "sandbox read-only", "sandbox workspace-write", "sandbox network on", "sandbox network off"} {
		found := false
		for _, info := range r.Matching("sandbox ") {
			if info.Name == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("subcommand %q is not suggested by /sandbox ", want)
		}
	}
	if got := r.Matching("sandbox network "); len(got) != 2 {
		t.Fatalf("network suggestions = %+v, want on and off", got)
	}
}
