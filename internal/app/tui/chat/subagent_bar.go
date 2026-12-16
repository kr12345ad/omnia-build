package chat

import (
	"strings"

	"github.com/genai-io/tui-go"
	"github.com/genai-io/tui-go/ansi"
)

// SubagentBar is the one-line context bar shown above the composer while the
// main transcript is focused on a subagent session, mirroring OpenCode's
// "<parent> › <agent> · <title>" location line with the Esc-back hint.
type SubagentBar struct {
	tui.Cache
	parent string
	agent  string
	title  string
	status string
}

// NewSubagentBar creates a hidden subagent context bar.
func NewSubagentBar() *SubagentBar { return &SubagentBar{} }

// Set updates the focused subagent context. Empty values hide the bar.
func (b *SubagentBar) Set(parent, agent, title, status string) {
	parent, agent, title, status = strings.TrimSpace(parent), strings.TrimSpace(agent), strings.TrimSpace(title), strings.TrimSpace(status)
	if b.parent == parent && b.agent == agent && b.title == title && b.status == status {
		return
	}
	b.parent, b.agent, b.title, b.status = parent, agent, title, status
	b.Invalidate()
}

// Clear hides the bar.
func (b *SubagentBar) Clear() { b.Set("", "", "", "") }

// Visible reports whether a subagent context is active.
func (b *SubagentBar) Visible() bool {
	return b != nil && (b.agent != "" || b.title != "" || b.parent != "")
}

func (b *SubagentBar) Render(ctx tui.RenderContext, width int) tui.Lines {
	return b.Cache.Render(ctx, width, func(cols int) []string {
		if !b.Visible() {
			return []string{}
		}
		th := ctx.ThemeOrDefault()
		effective := max(1, cols-1)

		agent := b.agent
		if agent == "" {
			agent = "subagent"
		}
		var left strings.Builder
		// Below 80 columns the parent title is dropped, matching OpenCode's
		// compact child-session header.
		if b.parent != "" && cols >= 80 {
			left.WriteString(th.Fg(th.Muted, b.parent))
			left.WriteString(th.Fg(th.Dim, " › "))
		}
		left.WriteString(th.Fg(th.Accent, agent))
		if b.title != "" {
			left.WriteString(th.Fg(th.Dim, " · "))
			left.WriteString(th.Fg(th.Text, b.title))
		}

		rightLabel := "esc main session"
		if cols < 80 {
			rightLabel = "esc back"
		}
		right := th.Fg(th.Muted, rightLabel)
		if b.status != "" {
			right = th.Fg(th.Dim, b.status) + th.Fg(th.Dim, " · ") + right
		}
		rightW := ansi.Width(right)
		leftText := left.String()
		leftW := ansi.Width(leftText)
		if leftW+rightW+1 > effective {
			leftText = ansi.Truncate(leftText, max(0, effective-rightW-1), "…")
			leftW = ansi.Width(leftText)
		}
		row := leftText
		if rightW > 0 && effective >= rightW {
			gap := max(1, effective-leftW-rightW)
			if leftW+gap+rightW > effective {
				gap = max(0, effective-leftW-rightW)
			}
			row = leftText + strings.Repeat(" ", gap) + right
		}
		if ansi.Width(row) > effective {
			row = ansi.Truncate(row, effective, "…")
		}
		return []string{row}
	})
}
