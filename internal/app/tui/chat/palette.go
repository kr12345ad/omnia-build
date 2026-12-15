package chat

import (
	"strings"

	"github.com/genai-io/tui-go/theme"
)

// San's canonical palette mirrored from internal/app/tuilegacy/widgets/theme.go
// and internal/app/tuilegacy/welcome.go so tui preserves San's exact visual identity.

// DarkTheme returns San's canonical dark theme palette.
func DarkTheme() *theme.Theme {
	return &theme.Theme{
		Name:           "dark",
		Appearance:     theme.AppearanceDark,
		Profile:        theme.DetectProfile(),
		Version:        1,
		Text:           theme.Hex("#D8E2F0"),
		TextBright:     theme.Hex("#EDF3FA"),
		Muted:          theme.Hex("#9AAEC4"),
		Dim:            theme.Hex("#64748B"),
		Accent:         theme.Hex("#8BB8FF"),
		Focus:          theme.Hex("#80A8F1"),
		Success:        theme.Hex("#86D9A3"),
		Warning:        theme.Hex("#E8BD70"),
		Error:          theme.Hex("#F59B9B"),
		Border:         theme.Hex("#30445E"),
		BorderFocus:    theme.Hex("#80A8F1"),
		SurfaceBg:      theme.Hex("#142035"),
		SelectionBg:    theme.Hex("#30445E"),
		SelectionFg:    theme.Hex("#EDF3FA"),
		ScrollbarTrack: theme.Hex("#30445E"),
		ScrollbarThumb: theme.Hex("#9AAEC4"),
	}
}

// LightTheme returns San's canonical light theme palette.
func LightTheme() *theme.Theme {
	return &theme.Theme{
		Name:           "light",
		Appearance:     theme.AppearanceLight,
		Profile:        theme.DetectProfile(),
		Version:        2,
		Text:           theme.Hex("#1F2937"),
		TextBright:     theme.Hex("#111827"),
		Muted:          theme.Hex("#57606A"),
		Dim:            theme.Hex("#64748B"),
		Accent:         theme.Hex("#475569"),
		Focus:          theme.Hex("#305C9F"),
		Success:        theme.Hex("#15803D"),
		Warning:        theme.Hex("#9A6700"),
		Error:          theme.Hex("#B91C1C"),
		Border:         theme.Hex("#CFD8E3"),
		BorderFocus:    theme.Hex("#305C9F"),
		SurfaceBg:      theme.Hex("#F1F5F9"),
		SelectionBg:    theme.Hex("#DBEAFE"),
		SelectionFg:    theme.Hex("#111827"),
		ScrollbarTrack: theme.Hex("#CFD8E3"),
		ScrollbarThumb: theme.Hex("#64748B"),
	}
}

// yoloColor returns San's violet YOLO mode color (distinct from Error red).
func yoloColor(th *theme.Theme) theme.Color {
	if th != nil && th.Appearance == theme.AppearanceLight {
		return theme.Hex("#6D28D9")
	}
	return theme.Hex("#C4B5FD")
}

// rainbowColors returns the Ultrawork mode gradient: red/orange/yellow/
// green/blue/violet, tuned for contrast on dark and light backgrounds.
func rainbowColors(th *theme.Theme) []theme.Color {
	if th != nil && th.Appearance == theme.AppearanceLight {
		return []theme.Color{
			theme.Hex("#DC2626"),
			theme.Hex("#EA580C"),
			theme.Hex("#B7791F"),
			theme.Hex("#15803D"),
			theme.Hex("#2563EB"),
			theme.Hex("#7C3AED"),
		}
	}
	return []theme.Color{
		theme.Hex("#FF7A7A"),
		theme.Hex("#FFB86B"),
		theme.Hex("#F9E27D"),
		theme.Hex("#7BE495"),
		theme.Hex("#74B9FF"),
		theme.Hex("#C39BFF"),
	}
}

// rainbowText styles each non-space rune with the next rainbow color.
func rainbowText(th *theme.Theme, text string) string {
	colors := rainbowColors(th)
	var b strings.Builder
	next := 0
	for _, r := range text {
		if r == ' ' {
			b.WriteRune(r)
			continue
		}
		b.WriteString(th.Fg(colors[next%len(colors)], string(r)))
		next++
	}
	return b.String()
}

// separatorColor returns San's neutral composer horizontal rule color.
func separatorColor(th *theme.Theme) theme.Color {
	if th != nil && th.Appearance == theme.AppearanceLight {
		return theme.Hex("#A1A1AA")
	}
	return theme.Hex("#71717A")
}

// errorSurfaceBg returns a subtle error surface tint for failed shell cards.
func errorSurfaceBg(th *theme.Theme) theme.Color {
	if th != nil && th.Appearance == theme.AppearanceLight {
		return theme.Hex("#FEF2F2")
	}
	return theme.Hex("#2D181E")
}

// logoColors returns the three-tier Daoist emblem hues (begonia rose -> wisteria -> Focus blue).
func logoColors(th *theme.Theme) [3]theme.Color {
	if th != nil && th.Appearance == theme.AppearanceLight {
		return [3]theme.Color{
			theme.Hex("#C94E78"),
			theme.Hex("#7A4CE0"),
			th.Focus,
		}
	}
	focus := theme.Hex("#80A8F1")
	if th != nil {
		focus = th.Focus
	}
	return [3]theme.Color{
		theme.Hex("#F29CB8"),
		theme.Hex("#BC9DF9"),
		focus,
	}
}
