package shellengine

import (
	"context"
	"errors"
	"testing"
)

func TestPatternStream(t *testing.T) {
	s, err := PatternStream("FATAL:", `panic\(`)
	if err != nil {
		t.Fatalf("PatternStream: %v", err)
	}
	if got := s.Match("all good"); got != "" {
		t.Fatalf("unexpected match %q", got)
	}
	if got := s.Match("prefix FATAL: exploded"); got != "FATAL:" {
		t.Fatalf("Match = %q, want FATAL:", got)
	}
	if got := s.Match("panic(foo)"); got != "panic(" {
		t.Fatalf("Match = %q, want panic(", got)
	}
}

func TestPatternStreamInvalid(t *testing.T) {
	if _, err := PatternStream("("); err == nil {
		t.Fatal("expected error for invalid regexp")
	}
}

func TestPatternStreamEmpty(t *testing.T) {
	s, err := PatternStream()
	if err != nil {
		t.Fatalf("PatternStream: %v", err)
	}
	if got := s.Match("anything"); got != "" {
		t.Fatalf("unexpected match %q", got)
	}
}

func TestPatternStreamAcrossChunkBoundary(t *testing.T) {
	sess := newTestSession(t, Config{PromptGrace: -1})
	stream, err := PatternStream("FATAL:")
	if err != nil {
		t.Fatal(err)
	}
	// "FATAL" and ": boom" are written in separate chunks; the carry in the
	// session lets the pattern still match.
	res, err := sess.RunWithStream(context.Background(), "printf 'FATAL'; sleep 0.15; printf ': boom'; sleep 5", stream)
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("error = %v, want ErrAborted (res=%+v)", err, res)
	}
	if res.AbortReason != "FATAL:" {
		t.Fatalf("AbortReason = %q, want FATAL:", res.AbortReason)
	}
}

func TestWithStreamContext(t *testing.T) {
	ctx := context.Background()
	if got := streamFromContext(WithStream(ctx, nil)); got != nil {
		t.Fatalf("nil stream not ignored: %v", got)
	}
	s := &Stream{Match: func(string) string { return "" }}
	if got := streamFromContext(WithStream(ctx, s)); got != s {
		t.Fatalf("stream not stored in context")
	}
}
