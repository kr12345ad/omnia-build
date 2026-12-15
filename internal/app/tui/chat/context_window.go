package chat

import (
	"fmt"
	"strconv"
	"strings"

	oldchat "github.com/genai-io/san/internal/app/tuilegacy/chat"
	"github.com/genai-io/tui-go"
	"github.com/genai-io/tui-go/ansi"
	"github.com/genai-io/tui-go/theme"
)

// NewContextWindowNotice renders /context as a compact, friendly context
// window card: a segmented rounded meter, a large fill reading, and a dot
// legend with category percentages and right-aligned token counts.
func NewContextWindowNotice(u oldchat.ContextUsage) *RichNotice {
	return &RichNotice{render: func(ctx tui.RenderContext, cols int) []string {
		return RenderContextWindow(u, cols, ctx.ThemeOrDefault())
	}}
}

type contextWindowCategory struct {
	label  string
	tokens int
	color  theme.Color
}

type contextWindowPalette struct {
	systemPrompt, systemTools, mcpTools, skills, memoryFiles, messages, free, buffer theme.Color
}

func contextPalette(th *theme.Theme) contextWindowPalette {
	light := th != nil && th.Appearance == theme.AppearanceLight
	if light {
		return contextWindowPalette{
			systemPrompt: theme.Hex("#2563EB"),
			systemTools:  theme.Hex("#7C3AED"),
			mcpTools:     theme.Hex("#DB2777"),
			skills:       theme.Hex("#0891B2"),
			memoryFiles:  theme.Hex("#EA580C"),
			messages:     theme.Hex("#16A34A"),
			free:         theme.Hex("#CBD5E1"),
			buffer:       theme.Hex("#94A3B8"),
		}
	}
	return contextWindowPalette{
		systemPrompt: theme.Hex("#4F8EF7"),
		systemTools:  theme.Hex("#9B7BFF"),
		mcpTools:     theme.Hex("#F472B6"),
		skills:       theme.Hex("#22D3EE"),
		memoryFiles:  theme.Hex("#FB923C"),
		messages:     theme.Hex("#4ADE80"),
		free:         theme.Hex("#333A45"),
		buffer:       theme.Hex("#525A68"),
	}
}

func formatContextTokens(n int) string {
	if n < 0 {
		n = 0
	}
	trim := func(v float64, suffix string) string {
		s := strconv.FormatFloat(v, 'f', 1, 64)
		s = strings.TrimSuffix(s, ".0")
		return s + suffix
	}
	switch {
	case n >= 1_000_000:
		return trim(float64(n)/1_000_000, "M")
	case n >= 1000:
		return trim(float64(n)/1000, "K")
	default:
		return strconv.Itoa(n)
	}
}

func formatContextPercent(tokens, window int) string {
	if window <= 0 {
		return ""
	}
	if tokens <= 0 {
		return "0%"
	}
	pct := float64(tokens) / float64(window) * 100
	if pct < 0.5 {
		return "<1%"
	}
	return fmt.Sprintf("%d%%", int(pct+0.5))
}

// apportionContext distributes total cells across counts proportionally using
// largest remainders, keeping zero categories at zero.
func apportionContext(counts []int, total int) []int {
	out := make([]int, len(counts))
	if total <= 0 {
		return out
	}
	sum := 0
	for _, n := range counts {
		sum += n
	}
	if sum <= 0 {
		return out
	}
	remainders := make([]float64, len(counts))
	assigned := 0
	for i, n := range counts {
		exact := float64(n) / float64(sum) * float64(total)
		out[i] = int(exact)
		remainders[i] = exact - float64(out[i])
		assigned += out[i]
	}
	for assigned < total {
		best := -1
		for i, n := range counts {
			if n <= 0 {
				continue
			}
			if best < 0 || remainders[i] > remainders[best] {
				best = i
			}
		}
		if best < 0 {
			break
		}
		out[best]++
		remainders[best] = -1
		assigned++
	}
	return out
}

func renderContextWindowBar(cats []contextWindowCategory, window, width int, th *theme.Theme) string {
	if window <= 0 || width <= 0 || len(cats) == 0 {
		return ""
	}
	counts := make([]int, len(cats))
	sum := 0
	for i, c := range cats {
		counts[i] = max(c.tokens, 0)
		sum += counts[i]
	}
	if sum <= 0 {
		return ""
	}
	target := int(float64(sum)/float64(window)*float64(width) + 0.5)
	target = min(max(target, 1), width)
	cells := apportionContext(counts, target)
	// Give every non-empty category at least one visible sliver when the bar
	// has room, matching how the legend explains tiny categories.
	if width > len(cats) {
		for i, c := range cats {
			if c.tokens > 0 && cells[i] == 0 {
				donor := -1
				for j := len(cells) - 1; j >= 0; j-- {
					if cells[j] > 1 && counts[j] > 0 {
						donor = j
						break
					}
				}
				if donor >= 0 {
					cells[donor]--
					cells[i]++
				}
			}
		}
	}
	var b strings.Builder
	pos := 0
	writeCell := func(color theme.Color) {
		glyph := "█"
		if pos == 0 {
			glyph = "▐"
		}
		if pos == width-1 {
			glyph = "▌"
		}
		b.WriteString(th.Fg(color, glyph))
		pos++
	}
	for i, c := range cats {
		for range cells[i] {
			if pos >= width {
				break
			}
			writeCell(c.color)
		}
	}
	// Any remaining cells are the unfilled tail; use the last (free/buffer)
	// segment color so the meter always spans its full width.
	tailColor := cats[len(cats)-1].color
	for pos < width {
		writeCell(tailColor)
	}
	return b.String()
}

// RenderContextWindow builds the /context display rows for one usage snapshot.
func RenderContextWindow(u oldchat.ContextUsage, cols int, th *theme.Theme) []string {
	if th == nil {
		th = DarkTheme()
	}
	cols = max(24, cols)
	contentW := max(20, cols-2)
	pal := contextPalette(th)
	raw := []contextWindowCategory{
		{label: "System prompt", tokens: max(u.SystemPrompt, 0), color: pal.systemPrompt},
		{label: "System tools", tokens: max(u.Tools, 0), color: pal.systemTools},
		{label: "MCP tools", tokens: max(u.MCPTools, 0), color: pal.mcpTools},
		{label: "Skills", tokens: max(u.Skills, 0), color: pal.skills},
		{label: "Memory files", tokens: max(u.MemoryFiles, 0), color: pal.memoryFiles},
		{label: "Messages", tokens: max(u.Messages, 0), color: pal.messages},
	}
	totalRaw := 0
	for _, c := range raw {
		totalRaw += c.tokens
	}
	used := totalRaw
	if u.ContextTokens > 0 {
		used = u.ContextTokens
		counts := make([]int, len(raw))
		for i, c := range raw {
			counts[i] = c.tokens
		}
		if totalRaw <= 0 {
			counts[len(counts)-1] = used
		} else {
			counts = apportionContext(counts, used)
		}
		for i := range raw {
			raw[i].tokens = counts[i]
		}
	}

	window := max(u.ContextWindow, 0)
	budget := u.ContextBudget
	if budget <= 0 || budget > window {
		budget = window
	}
	buffer := 0
	free := 0
	if window > 0 {
		buffer = max(window-budget, 0)
		free = max(budget-used, 0)
		if used >= budget {
			free = 0
		}
	}

	active := make([]contextWindowCategory, 0, len(raw)+2)
	for _, c := range raw {
		if c.tokens > 0 || (c.label == "Messages" && used > 0) {
			active = append(active, c)
		}
	}
	barCats := append([]contextWindowCategory(nil), active...)
	if window > 0 {
		barCats = append(barCats, contextWindowCategory{label: "Free space", tokens: free, color: pal.free})
		if buffer > 0 {
			barCats = append(barCats, contextWindowCategory{label: "Buffer", tokens: buffer, color: pal.buffer})
		}
	}

	title := "Context"
	barW := min(48, max(16, contentW-ansi.Width(title)-6))
	var rows []string
	if window > 0 {
		bar := renderContextWindowBar(barCats, window, barW, th)
		gap := max(2, contentW-ansi.Width(title)-ansi.Width(bar))
		rows = append(rows, "  "+th.Fg(th.Muted, title)+strings.Repeat(" ", gap)+bar)
	} else {
		rows = append(rows, "  "+th.Fg(th.Muted, title))
	}

	headline := formatContextTokens(used)
	if window > 0 {
		pct := formatContextPercent(used, window)
		headline = th.Style().Fg(th.TextBright).Bold().Render(pct) + "  " + th.Fg(th.Muted, formatContextTokens(used))
	} else {
		headline = th.Fg(th.TextBright, formatContextTokens(used))
	}
	rows = append(rows, "  "+headline, "")

	legend := append([]contextWindowCategory(nil), active...)
	if window > 0 {
		legend = append(legend, contextWindowCategory{label: "Free space", tokens: free, color: pal.free})
		legend = append(legend, contextWindowCategory{label: "Buffer", tokens: buffer, color: pal.buffer})
	}
	labelW := 0
	for _, c := range legend {
		labelW = max(labelW, ansi.Width(c.label))
	}
	pctW := 3
	tokW := 0
	for _, c := range legend {
		pctW = max(pctW, ansi.Width(formatContextPercent(c.tokens, window)))
		tokW = max(tokW, ansi.Width(formatContextTokens(c.tokens)))
	}
	for _, c := range legend {
		dot := th.Fg(c.color, "●")
		label := c.label
		pct := formatContextPercent(c.tokens, window)
		tokens := formatContextTokens(c.tokens)
		rightW := pctW + 2 + tokW
		leftBudget := contentW - 2 - ansi.Width(dot) - 1 - rightW - 1
		if ansi.Width(label) > leftBudget && leftBudget > 0 {
			label = ansi.Truncate(label, leftBudget, "…")
		}
		left := "  " + dot + " " + th.Fg(th.Text, label)
		right := ""
		if window > 0 {
			right += th.Fg(th.Muted, fmt.Sprintf("%*s", pctW, pct)) + "  "
		}
		right += th.Fg(th.Muted, fmt.Sprintf("%*s", tokW, tokens))
		pad := contentW - ansi.Width(left) - ansi.Width(right)
		if pad < 1 {
			pad = 1
		}
		rows = append(rows, left+strings.Repeat(" ", pad)+right)
	}
	if window <= 0 {
		rows = append(rows, "", "  "+th.Fg(th.Dim, "window unknown · set one with /context limit <window> <output>"))
	}
	rows = append(rows, "")
	return rows
}
