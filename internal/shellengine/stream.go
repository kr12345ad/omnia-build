package shellengine

import (
	"context"
	"fmt"
	"regexp"
)

// Stream is an early-abort hook. While a command runs, Match is called with
// each sanitized output chunk (stdout and stderr, in arrival order) for up to
// Window chunks. A short carry of preceding output (up to 256 bytes) is
// prepended to the chunk so patterns split across chunk boundaries still
// match. A non-empty return value aborts the command with StopAborted and
// becomes Result.AbortReason.
//
// Window <= 0 means DefaultStreamChunks. Match should be pure or guarded by the
// caller; the same Stream may be reused across runs when Match is stateless.
type Stream struct {
	Window int
	Match  func(chunk string) string
}

type streamContextKey struct{}

// WithStream returns a context whose next Run on a Pool or Session observes
// output with stream. A nil stream returns ctx unchanged.
func WithStream(ctx context.Context, stream *Stream) context.Context {
	if stream == nil {
		return ctx
	}
	return context.WithValue(ctx, streamContextKey{}, stream)
}

func streamFromContext(ctx context.Context) *Stream {
	if ctx == nil {
		return nil
	}
	stream, _ := ctx.Value(streamContextKey{}).(*Stream)
	return stream
}

// PatternStream compiles regex patterns into a Stream that aborts a command
// when any pattern matches an output chunk. The returned Stream is stateless
// and safe to reuse across runs. Invalid patterns return an error.
func PatternStream(patterns ...string) (*Stream, error) {
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("shellengine: stream pattern %q: %w", pattern, err)
		}
		compiled = append(compiled, re)
	}
	return &Stream{Match: func(chunk string) string {
		for i, re := range compiled {
			loc := re.FindStringIndex(chunk)
			if loc == nil {
				continue
			}
			if loc[1] > loc[0] {
				return chunk[loc[0]:loc[1]]
			}
			return patterns[i]
		}
		return ""
	}}, nil
}

// RunWithStream is shorthand for Run(WithStream(ctx, stream), command).
func (s *Session) RunWithStream(ctx context.Context, command string, stream *Stream) (Result, error) {
	return s.Run(WithStream(ctx, stream), command)
}

// RunWithStream is shorthand for Run(WithStream(ctx, stream), command).
func (p *Pool) RunWithStream(ctx context.Context, command string, stream *Stream) (Result, error) {
	return p.Run(WithStream(ctx, stream), command)
}
