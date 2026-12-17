package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/ctxinspect"
	"github.com/asheshgoplani/agent-deck/internal/ctxinspect/ctxtext"
	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/charmbracelet/lipgloss"
)

// AnalyticsPanel displays session analytics in a formatted panel
type AnalyticsPanel struct {
	analytics         *session.SessionAnalytics
	costMetrics       *costs.SessionMetrics
	childrenCostMicro int64
	childrenCount     int
	width             int
	height            int
	displaySettings   session.AnalyticsDisplaySettings
}

// NewAnalyticsPanel creates a new analytics panel
func NewAnalyticsPanel() *AnalyticsPanel {
	return &AnalyticsPanel{}
}

// SetDisplaySettings configures which sections to show
func (p *AnalyticsPanel) SetDisplaySettings(settings session.AnalyticsDisplaySettings) {
	p.displaySettings = settings
}

// SetAnalytics sets the session analytics data to display
func (p *AnalyticsPanel) SetAnalytics(a *session.SessionAnalytics) {
	p.analytics = a
}

// SetGeminiAnalytics projects Gemini analytics onto the unified SessionAnalytics
// representation so every CLI renders through one path.
func (p *AnalyticsPanel) SetGeminiAnalytics(a *session.GeminiSessionAnalytics) {
	p.analytics = a.ToSessionAnalytics()
}

// SetCostMetrics sets store-backed cost metrics and descendant rollup data.
func (p *AnalyticsPanel) SetCostMetrics(m *costs.SessionMetrics, childrenCostMicro int64, childrenCount int) {
	p.costMetrics = m
	p.childrenCostMicro = childrenCostMicro
	p.childrenCount = childrenCount
}

// SetSize sets the panel dimensions
func (p *AnalyticsPanel) SetSize(width, height int) {
	p.width = width
	p.height = height
}

// View renders the analytics panel through one unified renderer for all CLIs.
func (p *AnalyticsPanel) View() string {
	a := p.analytics
	hasTranscript := a != nil
	if !hasTranscript {
		if p.costMetrics == nil || (p.costMetrics.EventCount == 0 && p.childrenCount == 0) {
			return p.renderEmpty()
		}
		a = analyticsFromCostMetrics(p.costMetrics)
	}

	var b strings.Builder
	sectionsRendered := 0

	// Header
	b.WriteString(p.renderHeader())
	b.WriteString("\n")

	// Parse gaps: some transcript lines could not be read, so every number
	// below may be stale. Always shown, independent of display settings.
	if warning := p.renderParseGapWarningFor(a); warning != "" {
		b.WriteString(warning)
		b.WriteString("\n")
	}

	// Context bar (default: ON; skipped when there is no transcript context reading)
	if hasTranscript && p.displaySettings.GetShowContextBar() {
		b.WriteString(p.renderOccupancyBar(a.ContextUsage()))
		b.WriteString("\n\n")
		sectionsRendered++
	}

	// Token breakdown (default: OFF)
	if p.displaySettings.GetShowTokens() {
		b.WriteString(p.renderTokensFor(a))
		b.WriteString("\n")
		sectionsRendered++
	}

	// Session info (default: OFF)
	if p.displaySettings.GetShowSessionInfo() {
		b.WriteString(p.renderSessionInfoFor(a))
		b.WriteString("\n")
		sectionsRendered++
	}

	// Tool calls (default: ON)
	if p.displaySettings.GetShowTools() && len(a.ToolCalls) > 0 {
		b.WriteString(p.renderToolCallsFor(a))
		b.WriteString("\n")
		sectionsRendered++
	}

	// Cost estimate (default: OFF)
	hasCost := !hasTranscript || a.EstimatedCost > 0 ||
		(supportsDefaultSonnetEstimate(a.Model) && a.TotalTokens() > 0) ||
		(p.costMetrics != nil && p.costMetrics.CostMicrodollars > 0) || p.childrenCount > 0
	if p.displaySettings.GetShowCost() && hasCost {
		b.WriteString(p.renderCostFor(a, hasTranscript))
		sectionsRendered++
	}

	// If no sections were rendered, show a concise cost summary when cost-only
	// metrics exist under default settings, otherwise a minimal hint.
	if sectionsRendered == 0 {
		if !hasTranscript && p.displaySettings.GetShowContextBar() {
			b.WriteString(p.renderCostMetricsSummary())
		} else {
			dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim).Italic(true)
			b.WriteString(dimStyle.Render("Analytics available"))
			b.WriteString("\n")
			b.WriteString(dimStyle.Render("(enable sections in config.toml)"))
		}
	}

	return b.String()
}

func analyticsFromCostMetrics(m *costs.SessionMetrics) *session.SessionAnalytics {
	var span time.Duration
	if !m.FirstEventAt.IsZero() && !m.LastEventAt.IsZero() && m.LastEventAt.After(m.FirstEventAt) {
		span = m.LastEventAt.Sub(m.FirstEventAt)
	}
	return &session.SessionAnalytics{
		InputTokens:      int(m.InputTokens),
		OutputTokens:     int(m.OutputTokens),
		CacheReadTokens:  int(m.CacheReadTokens),
		CacheWriteTokens: int(m.CacheWriteTokens),
		TotalTurns:       m.EventCount,
		Duration:         span,
		StartTime:        m.FirstEventAt,
		LastActive:       m.LastEventAt,
	}
}

func (p *AnalyticsPanel) renderCostMetricsSummary() string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(ColorAccent)
	costStyle := lipgloss.NewStyle().Foreground(ColorGreen).Bold(true)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	m := p.costMetrics
	var b strings.Builder
	b.WriteString(labelStyle.Render("Usage"))
	b.WriteString("\n")

	costLine := fmt.Sprintf("  %s %s", dimStyle.Render("Cost:"), costStyle.Render(costs.FormatUSD(m.CostMicrodollars)))
	if p.childrenCount > 0 {
		costLine += fmt.Sprintf("  %s %s",
			dimStyle.Render(fmt.Sprintf("Children (%d):", p.childrenCount)),
			costStyle.Render("+"+costs.FormatUSD(p.childrenCostMicro)),
		)
	}
	b.WriteString(costLine + "\n")

	tokenLine := fmt.Sprintf("  %s %s", dimStyle.Render("Tokens:"), valueStyle.Render(formatNumber64(m.TotalTokens())))
	if hitRate := m.CacheHitRate(); hitRate > 0 {
		tokenLine += fmt.Sprintf("  %s %s",
			dimStyle.Render("Cache Hit:"),
			valueStyle.Render(fmt.Sprintf("%.1f%%", hitRate*100)),
		)
	}
	b.WriteString(tokenLine + "\n")
	return b.String()
}

// renderEmpty renders the panel when no analytics are available
func (p *AnalyticsPanel) renderEmpty() string {
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim).Italic(true)

	var b strings.Builder
	b.WriteString(p.renderHeader())
	b.WriteString("\n\n")
	b.WriteString(dimStyle.Render("No analytics available"))
	b.WriteString("\n")
	b.WriteString(dimStyle.Render("(No usage data yet)"))

	return b.String()
}

// renderHeader renders the panel header
func (p *AnalyticsPanel) renderHeader() string {
	headerStyle := lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)

	var b strings.Builder
	b.WriteString(headerStyle.Render("📊 Session Analytics"))
	b.WriteString("\n")
	lineLen := min(p.width-4, 40)
	if lineLen < 10 {
		lineLen = 40
	}
	b.WriteString(strings.Repeat("─", lineLen))

	return b.String()
}

// renderParseGapWarningFor reports transcript lines that could not be read.
// Returns "" when the transcript parsed cleanly. A skipped line can be the
// most recent usage record, so the totals must not be presented as complete.
func (p *AnalyticsPanel) renderParseGapWarningFor(a *session.SessionAnalytics) string {
	if !a.HasParseGaps() {
		return ""
	}
	warnStyle := lipgloss.NewStyle().Foreground(ColorYellow)
	plural := "lines"
	if a.ParseGaps == 1 {
		plural = "line"
	}
	return warnStyle.Render(fmt.Sprintf(
		"⚠ %d transcript %s unparsed — totals may be stale",
		a.ParseGaps, plural,
	))
}

// renderOccupancyBar draws one context reading with its trust attached.
//
// Three shapes, because the denominator has three states (issue #2026):
//
//   - established window: a filled bar and a plain percentage;
//   - inferred window (model-id table): the same bar, the percentage marked
//     "≈" and the word "inferred", so a figure the deck guessed never looks
//     like one it measured;
//   - unknown or disproved window: an indeterminate bar and no percentage.
//     A reading over 100% is not clamped to a full bar — a full bar says
//     "compact now", and what the reading actually proves is that the window
//     is wrong. It names the usage and the figure it exceeded; a window that
//     could not be resolved names the remedy instead.
func (p *AnalyticsPanel) renderOccupancyBar(u ctxinspect.Occupancy) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)
	label := labelStyle.Render("Context")

	// Bar width (max 30 chars for the bar itself)
	maxBarWidth := 30
	if p.width > 0 && p.width < 50 {
		maxBarWidth = p.width - 20
		if maxBarWidth < 10 {
			maxBarWidth = 10
		}
	}

	if !u.Known {
		bar := dimStyle.Render(strings.Repeat("·", maxBarWidth))
		var note string
		if u.OverLimit {
			note = lipgloss.NewStyle().Foreground(ColorRed).Bold(true).Render(
				fmt.Sprintf("%s over the %s window (%s) — window unknown",
					ctxtext.TokenAmount(u.Used), ctxtext.TokenAmount(u.Window.Tokens), u.Window.Source))
		} else {
			note = dimStyle.Render("window unknown — " + ctxtext.WindowRemedy())
		}
		return fmt.Sprintf("%s [%s] %s", label, bar, note)
	}

	percent := u.Percent
	var barColor lipgloss.Color
	switch {
	case percent < 60:
		barColor = ColorGreen
	case percent < 80:
		barColor = ColorYellow
	default:
		barColor = ColorRed
	}
	barStyle := lipgloss.NewStyle().Foreground(barColor)

	filledWidth := int(percent / 100 * float64(maxBarWidth))
	if filledWidth > maxBarWidth {
		filledWidth = maxBarWidth
	}
	bar := barStyle.Render(strings.Repeat("█", filledWidth)) +
		dimStyle.Render(strings.Repeat("░", maxBarWidth-filledWidth))

	percentStr := fmt.Sprintf("%.1f%%", percent)
	suffix := ""
	if u.Inferred {
		percentStr = "≈" + percentStr
		suffix = " " + dimStyle.Render("(window inferred from model id)")
	}
	percentStyle := lipgloss.NewStyle().Foreground(barColor).Bold(true)
	return fmt.Sprintf("%s [%s] %s%s", label, bar, percentStyle.Render(percentStr), suffix)
}

func (p *AnalyticsPanel) renderTokensFor(a *session.SessionAnalytics) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(ColorAccent)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	var b strings.Builder
	b.WriteString(labelStyle.Render("Tokens"))
	b.WriteString("\n")

	// Input/Output row
	b.WriteString(fmt.Sprintf("  %s %s  %s %s\n",
		dimStyle.Render("In:"),
		valueStyle.Render(formatNumber(a.InputTokens)),
		dimStyle.Render("Out:"),
		valueStyle.Render(formatNumber(a.OutputTokens)),
	))

	// Cache / thinking / tool rows
	if a.CacheIncludedInInput || a.ThoughtsTokens > 0 || a.ToolTokens > 0 {
		if a.CacheReadTokens > 0 || a.ThoughtsTokens > 0 {
			b.WriteString(fmt.Sprintf("  %s %s  %s %s\n",
				dimStyle.Render("Cached:"),
				valueStyle.Render(formatNumber(a.CacheReadTokens)),
				dimStyle.Render("Thinking:"),
				valueStyle.Render(formatNumber(a.ThoughtsTokens)),
			))
			if a.CacheReadTokens > 0 {
				nonCachedInput := a.InputTokens
				if a.CacheIncludedInInput {
					nonCachedInput = max(a.InputTokens-a.CacheReadTokens, 0)
				}
				if hitRate := costs.CacheHitRate(int64(nonCachedInput), int64(a.CacheReadTokens), 0); hitRate > 0 {
					b.WriteString(fmt.Sprintf("  %s %s\n",
						dimStyle.Render("Cache Hit:"),
						valueStyle.Render(fmt.Sprintf("%.1f%%", hitRate*100)),
					))
				}
			}
		}
		if a.ToolTokens > 0 {
			b.WriteString(fmt.Sprintf("  %s %s\n",
				dimStyle.Render("Tool:"),
				valueStyle.Render(formatNumber(a.ToolTokens)),
			))
		}
	} else if a.CacheReadTokens > 0 || a.CacheWriteTokens > 0 {
		b.WriteString(fmt.Sprintf("  %s %s  %s %s\n",
			dimStyle.Render("Cache Read:"),
			valueStyle.Render(formatNumber(a.CacheReadTokens)),
			dimStyle.Render("Write:"),
			valueStyle.Render(formatNumber(a.CacheWriteTokens)),
		))
		if hitRate := costs.CacheHitRate(
			int64(a.InputTokens),
			int64(a.CacheReadTokens),
			int64(a.CacheWriteTokens),
		); hitRate > 0 {
			b.WriteString(fmt.Sprintf("  %s %s\n",
				dimStyle.Render("Cache Hit:"),
				valueStyle.Render(fmt.Sprintf("%.1f%%", hitRate*100)),
			))
		}
	}

	// Total row
	totalStyle := lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
	b.WriteString(fmt.Sprintf("  %s %s\n",
		dimStyle.Render("Total:"),
		totalStyle.Render(formatNumber(a.TotalTokens())),
	))

	return b.String()
}

func (p *AnalyticsPanel) renderSessionInfoFor(a *session.SessionAnalytics) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(ColorAccent)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	var b strings.Builder
	b.WriteString(labelStyle.Render("Session"))
	b.WriteString("\n")

	// Duration
	durationStr := formatDuration(a.Duration)
	b.WriteString(fmt.Sprintf("  %s %s",
		dimStyle.Render("Duration:"),
		valueStyle.Render(durationStr),
	))

	// Turns
	b.WriteString(fmt.Sprintf("  %s %s\n",
		dimStyle.Render("Turns:"),
		valueStyle.Render(fmt.Sprintf("%d", a.TotalTurns)),
	))

	// Average turn duration
	if a.TotalTurns > 0 && a.Duration > 0 {
		avgTurn := a.Duration / time.Duration(a.TotalTurns)
		b.WriteString(fmt.Sprintf("  %s %s\n",
			dimStyle.Render("Avg Turn:"),
			valueStyle.Render(formatDuration(avgTurn)),
		))
	}

	// Start time if available
	if !a.StartTime.IsZero() {
		timeStr := a.StartTime.Format("Jan 2 15:04")
		b.WriteString(fmt.Sprintf("  %s %s\n",
			dimStyle.Render("Started:"),
			valueStyle.Render(timeStr),
		))
	}

	return b.String()
}

func (p *AnalyticsPanel) renderToolCallsFor(a *session.SessionAnalytics) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	toolStyle := lipgloss.NewStyle().Foreground(ColorPurple)
	countStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	var b strings.Builder
	b.WriteString(labelStyle.Render("Tools"))
	b.WriteString("\n")

	// Sort tools by count (descending)
	tools := make([]session.ToolCall, len(a.ToolCalls))
	copy(tools, a.ToolCalls)
	sort.Slice(tools, func(i, j int) bool {
		return tools[i].Count > tools[j].Count
	})

	// Show top 5
	maxTools := 5
	if len(tools) < maxTools {
		maxTools = len(tools)
	}

	for i := 0; i < maxTools; i++ {
		tool := tools[i]
		b.WriteString(fmt.Sprintf("  %s %s\n",
			toolStyle.Render(tool.Name),
			countStyle.Render(fmt.Sprintf("(%d)", tool.Count)),
		))
	}

	// Show "and N more" if there are more tools
	if len(tools) > 5 {
		b.WriteString(countStyle.Render(fmt.Sprintf("  ...and %d more\n", len(tools)-5)))
	}

	return b.String()
}

// renderCostFor renders the session cost, preferring store-backed priced cost
// over the transcript fallback when available.
func (p *AnalyticsPanel) renderCostFor(a *session.SessionAnalytics, hasTranscript bool) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(ColorGreen).Bold(true)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	var b strings.Builder
	b.WriteString(labelStyle.Render("Cost"))
	b.WriteString("\n")

	if p.costMetrics != nil && (p.costMetrics.CostMicrodollars > 0 || !hasTranscript) {
		b.WriteString(fmt.Sprintf("  %s %s\n",
			dimStyle.Render("Total:"),
			valueStyle.Render(costs.FormatUSD(p.costMetrics.CostMicrodollars)),
		))
		if len(p.costMetrics.Models) > 1 || (!hasTranscript && len(p.costMetrics.Models) > 0) {
			for _, entry := range sortedModelCosts(p.costMetrics.Models) {
				b.WriteString(fmt.Sprintf("    %s %s\n",
					dimStyle.Render(entry.model+":"),
					valueStyle.Render(costs.FormatUSD(entry.cost)),
				))
			}
		}
	} else {
		// Use precomputed estimate, or fall back to default Sonnet pricing only
		// for Claude/MiniMax/empty models so Codex/Antigravity sessions never
		// display a fabricated Claude dollar figure when store metrics are absent.
		cost := a.EstimatedCost
		if cost == 0 && supportsDefaultSonnetEstimate(a.Model) && a.TotalTokens() > 0 {
			cost = a.CalculateCost("default")
		}

		if cost > 0 {
			costStr := fmt.Sprintf("$%.4f", cost)
			b.WriteString(fmt.Sprintf("  %s %s\n",
				dimStyle.Render("Estimated:"),
				valueStyle.Render(costStr),
			))
		} else if p.childrenCount == 0 {
			b.WriteString(dimStyle.Render("  (calculating...)\n"))
		}
	}

	if p.childrenCount > 0 {
		b.WriteString(fmt.Sprintf("  %s %s\n",
			dimStyle.Render(fmt.Sprintf("Children (%d):", p.childrenCount)),
			valueStyle.Render("+"+costs.FormatUSD(p.childrenCostMicro)),
		))
	}

	return b.String()
}

// supportsDefaultSonnetEstimate reports whether a model ID is eligible for the
// legacy Claude Sonnet transcript cost fallback when store metrics are absent.
func supportsDefaultSonnetEstimate(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return lower == "" || strings.HasPrefix(lower, "claude") || strings.HasPrefix(lower, "minimax")
}

type modelCostEntry struct {
	model string
	cost  int64
}

func sortedModelCosts(byModel map[string]int64) []modelCostEntry {
	entries := make([]modelCostEntry, 0, len(byModel))
	for model, cost := range byModel {
		entries = append(entries, modelCostEntry{model: model, cost: cost})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].cost != entries[j].cost {
			return entries[i].cost > entries[j].cost
		}
		return entries[i].model < entries[j].model
	})
	return entries
}

// formatNumber formats an integer with comma separators
func formatNumber(n int) string {
	return formatNumber64(int64(n))
}

func formatNumber64(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}

	str := fmt.Sprintf("%d", n)
	result := make([]byte, 0, len(str)+(len(str)-1)/3)

	for i, c := range str {
		if i > 0 && (len(str)-i)%3 == 0 {
			result = append(result, ',')
		}
		result = append(result, byte(c)) // #nosec G115 -- c iterates a numeric-only string ('0'-'9'), always ASCII range
	}

	return string(result)
}

// formatDuration formats a duration in a human-readable way
func formatDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}

	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60
	seconds := int(d.Seconds()) % 60

	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	}
	return fmt.Sprintf("%ds", seconds)
}
