package fs

import (
	"context"
	"fmt"

	"github.com/genai-io/san/internal/sandbox"
)

// shellSandbox resolves the sandbox profile for a shell call. Hosts attach it
// to the tool context; without one, commands run unconfined.
func shellSandbox(ctx context.Context) sandbox.Profile {
	if profile, ok := sandbox.ProfileFromContext(ctx); ok {
		return profile
	}
	return sandbox.Profile{}
}

// requireSandbox refuses to start a shell when confinement was requested but
// the platform cannot provide it. Running unconfined while a mode is set would
// silently pretend the command is contained.
func requireSandbox(profile sandbox.Profile) error {
	if err := sandbox.Check(profile); err != nil {
		return fmt.Errorf("sandbox %s is enabled but unavailable: %w; run /sandbox off to disable it", profile.Mode, err)
	}
	return nil
}
