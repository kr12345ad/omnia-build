package tool

import (
	"context"
	"strings"
	"testing"

	sdkagent "github.com/genai-io/sdk-go/pkg/agent"
	"github.com/genai-io/sdk-go/pkg/ai"
)

func TestUltraworkReserveBudget(t *testing.T) {
	s := NewUltraworkState()
	if s.Active() {
		t.Fatal("new state should be inactive")
	}
	if managed, ok := s.ReserveLaunch(); managed || !ok {
		t.Fatalf("inactive ReserveLaunch = %v, %v", managed, ok)
	}
	s.SetActive(true)
	if !s.Active() {
		t.Fatal("state should be active")
	}
	for i := 1; i <= UltraworkMaxSubagents; i++ {
		managed, ok := s.ReserveLaunch()
		if !managed || !ok {
			t.Fatalf("launch %d: managed=%v ok=%v", i, managed, ok)
		}
		if got := s.Launched(); got != i {
			t.Fatalf("Launched = %d, want %d", got, i)
		}
	}
	if managed, ok := s.ReserveLaunch(); !managed || ok {
		t.Fatalf("launch beyond max: managed=%v ok=%v, want managed true ok false", managed, ok)
	}
	if got := s.Launched(); got != UltraworkMaxSubagents {
		t.Fatalf("rejected launch changed count to %d", got)
	}
	s.ReleaseLaunch()
	if got := s.Launched(); got != UltraworkMaxSubagents-1 {
		t.Fatalf("ReleaseLaunch left %d, want %d", got, UltraworkMaxSubagents-1)
	}
	s.Reset()
	if got := s.Launched(); got != 0 {
		t.Fatalf("Reset left %d", got)
	}
	s.SetActive(false)
	if s.Active() {
		t.Fatal("state should be inactive")
	}
}

func TestUltraworkGateRequiresFourThenCapsAtEight(t *testing.T) {
	s := NewUltraworkState()
	s.SetActive(true)
	gate := s.Gate()
	call := func(name string) (blocked bool, reason string) {
		d, err := gate(context.Background(), sdkagent.PreToolContext{Call: ai.ToolCall{Name: name}})
		if err != nil {
			t.Fatalf("gate(%s): %v", name, err)
		}
		return d.Block, d.Reason
	}
	if blocked, reason := call(ToolBash); !blocked || !strings.Contains(reason, "4-8") {
		t.Fatalf("Bash before fan-out: blocked=%v reason=%q", blocked, reason)
	}
	if blocked, reason := call(ToolAgent); blocked {
		t.Fatalf("Agent before fan-out blocked: %q", reason)
	}
	for i := range UltraworkMinSubagents {
		if managed, ok := s.ReserveLaunch(); !managed || !ok {
			t.Fatalf("reserve %d failed", i)
		}
	}
	if blocked, reason := call(ToolBash); blocked {
		t.Fatalf("Bash after 4 launches blocked: %q", reason)
	}
	if blocked, _ := call(ToolAgent); blocked {
		t.Fatal("Agent launch 5 should be allowed")
	}
	for s.Launched() < UltraworkMaxSubagents {
		if managed, ok := s.ReserveLaunch(); !managed || !ok {
			t.Fatal("reserve up to max failed")
		}
	}
	if blocked, reason := call(ToolAgent); !blocked || !strings.Contains(reason, "maximum 8") {
		t.Fatalf("Agent launch 8+1: blocked=%v reason=%q", blocked, reason)
	}
}

func TestUltraworkContextCarriesState(t *testing.T) {
	if UltraworkFromContext(context.Background()) != nil {
		t.Fatal("background context should have no state")
	}
	s := NewUltraworkState()
	got := UltraworkFromContext(WithUltrawork(context.Background(), s))
	if got != s {
		t.Fatalf("context state = %p, want %p", got, s)
	}
}

func TestUltraworkDirectiveAndNudgeText(t *testing.T) {
	directive := UltraworkDirective()
	for _, want := range []string{"4", "8", "Agent", "ULTRAWORK MODE"} {
		if !strings.Contains(directive, want) {
			t.Fatalf("directive missing %q:\n%s", want, directive)
		}
	}
	nudge := UltraworkNudge(1)
	if !strings.Contains(nudge, "1 of the required 4") || !strings.Contains(nudge, "3 more") {
		t.Fatalf("nudge text = %q", nudge)
	}
}
