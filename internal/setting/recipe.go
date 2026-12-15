package setting

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	// DefaultRecipeAfterMessages is the number of user prompts a session needs
	// before Omnia Build automatically captures a deterministic recipe.
	DefaultRecipeAfterMessages = 6
	// MaxRecipeAfterMessages bounds the configurable auto-capture threshold.
	MaxRecipeAfterMessages = 100
)

// RecipeSettings controls automatic Workspace Recipe learning. Auto-capture is
// opt-out: nil Auto means enabled, matching Omnia's default. AfterMessages is
// the user prompt threshold; zero keeps the default of six.
type RecipeSettings struct {
	Auto          *bool `json:"auto,omitempty"`
	AfterMessages int   `json:"afterMessages,omitempty"`
}

// AutoOn reports whether automatic recipe capture is enabled. Unset defaults on.
func (r RecipeSettings) AutoOn() bool { return r.Auto == nil || *r.Auto }

// ResolvedAfterMessages returns a usable prompt threshold.
func (r RecipeSettings) ResolvedAfterMessages() int {
	switch {
	case r.AfterMessages <= 0:
		return DefaultRecipeAfterMessages
	case r.AfterMessages > MaxRecipeAfterMessages:
		return MaxRecipeAfterMessages
	default:
		return r.AfterMessages
	}
}

// Recipe returns the live recipe settings with defaults resolved.
func (s *Settings) Recipe() RecipeSettings {
	var cfg RecipeSettings
	if s != nil {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if s.data != nil {
			cfg = s.data.Recipe
		}
	}
	if cfg.Auto != nil {
		v := *cfg.Auto
		cfg.Auto = &v
	}
	cfg.AfterMessages = cfg.ResolvedAfterMessages()
	return cfg
}

// RecipeAuto reports whether auto-capture is enabled (default true).
func (s *Settings) RecipeAuto() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data == nil || s.data.Recipe.AutoOn()
}

// RecipeAfterMessages returns the configured prompt threshold (default 6).
func (s *Settings) RecipeAfterMessages() int {
	if s == nil {
		return DefaultRecipeAfterMessages
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data == nil {
		return DefaultRecipeAfterMessages
	}
	return s.data.Recipe.ResolvedAfterMessages()
}

func mergeRecipeSettings(base, overlay RecipeSettings) RecipeSettings {
	return RecipeSettings{
		Auto:          coalescePtr(overlay.Auto, base.Auto),
		AfterMessages: coalesceInt(overlay.AfterMessages, base.AfterMessages),
	}
}

// SaveRecipeSettings persists the nonzero fields in patch at scope without
// replacing the other recipe setting.
func SaveRecipeSettings(cwd string, scope Scope, patch RecipeSettings) error {
	if scope != ScopeUser && scope != ScopeProject {
		return fmt.Errorf("invalid settings scope: %q", scope)
	}
	if patch.AfterMessages < 0 || patch.AfterMessages > MaxRecipeAfterMessages {
		return fmt.Errorf("recipe prompt threshold must be between 1 and %d", MaxRecipeAfterMessages)
	}
	dir := NewLoaderForCwd(cwd).dir(scope)
	if dir == "" {
		return os.ErrNotExist
	}
	return mutateSettingsPath(filepath.Join(dir, "settings.json"), func(d *Data) {
		if patch.Auto != nil {
			v := *patch.Auto
			d.Recipe.Auto = &v
		}
		if patch.AfterMessages > 0 {
			d.Recipe.AfterMessages = patch.AfterMessages
		}
	})
}
