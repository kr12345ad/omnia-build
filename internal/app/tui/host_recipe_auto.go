package tui

import (
	"github.com/genai-io/san/internal/app/tui/chat"
)

// handleRecipeAuto is kept for command compatibility. Workspace recipes are
// never auto-created from a session; only an explicit /recipe new saves one.
// Session recaps remain available through /recap and automatic away recaps.
func (h *Host) handleRecipeAuto(_ string) {
	h.recipeAuto = false
	h.addNotice(chat.NoticeInfo, "Automatic recipe creation is off. Recipes are only created manually with /recipe new <name>; use /recap for a session recap.")
}
