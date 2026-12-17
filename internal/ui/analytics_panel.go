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
	now               func() time.Time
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

	// Header with model (and effort when recorded by the CLI)
	b.WriteString(p.renderHeaderFor(a))
	b.WriteString("\n")

	// Parse gaps: some transcript lines could not be read, so every number
	// below may be stale. Always shown, independent of display settings.
	if warning := p.renderParseGapWarningFor(a); warning != "" {
		b.WriteString(warning)
		b.WriteString("\n")
	}

	// Default three-line summary: Context, Spend, Pace.
	var summaryLines []string
	if hasTranscript && p.displaySettings.GetShowContextBar() {
		summaryLines = append(summaryLines, p.renderOccupancyBarWithPeak(a.ContextUsage(), a.PeakContextTokens))
	}
	if p.showSpendLine() {
		if line := p.renderSpendLine(a, hasTranscript); line != "" {
			summaryLines = append(summaryLines, line)
		}
	}
	if p.showPaceLine() {
		if line := p.renderPaceLine(a); line != "" {
			summaryLines = append(summaryLines, line)
		}
	}
	if len(summaryLines) > 0 {
		b.WriteString(strings.Join(summaryLines, "\n"))
		b.WriteString("\n")
		sectionsRendered += len(summaryLines)
	}

	// Opt-in detail sections (all default OFF; controlled by show_* settings).
	var detailSections []string
	if p.displaySettings.GetShowTokens() {
		detailSections = append(detailSections, p.renderTokensFor(a))
	}
	if p.displaySettings.GetShowSessionInfo() {
		detailSections = append(detailSections, p.renderSessionInfoFor(a))
	}
	if p.displaySettings.GetShowTools() && len(a.ToolCalls) > 0 {
		detailSections = append(detailSections, p.renderToolCallsFor(a))
	}
	hasCost := !hasTranscript || a.EstimatedCost > 0 ||
		(supportsDefaultSonnetEstimate(a.Model) && a.TotalTokens() > 0) ||
		(p.costMetrics != nil && p.costMetrics.CostMicrodollars > 0) || p.childrenCount > 0
	if p.displaySettings.GetShowCost() && hasCost {
		detailSections = append(detailSections, p.renderCostFor(a, hasTranscript))
	}
	if len(detailSections) > 0 {
		if len(summaryLines) > 0 {
			b.WriteString("\n")
		}
		for i, sec := range detailSections {
			b.WriteString(sec)
			if i < len(detailSections)-1 && !strings.HasSuffix(sec, "\n\n") {
				b.WriteString("\n")
			}
			sectionsRendered++
		}
	}

	// If no sections were rendered, show a minimal hint.
	if sectionsRendered == 0 {
		dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim).Italic(true)
		b.WriteString(dimStyle.Render("Analytics available"))
		b.WriteString("\n")
		b.WriteString(dimStyle.Render("(enable sections in config.toml)"))
	}

	return b.String()
}

func (p *AnalyticsPanel) nowTime() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *AnalyticsPanel) showSpendLine() bool {
	return p.displaySettings.ShowCost == nil || *p.displaySettings.ShowCost
}

func (p *AnalyticsPanel) showPaceLine() bool {
	return p.displaySettings.ShowSessionInfo == nil || *p.displaySettings.ShowSessionInfo
}

func analyticsFromCostMetrics(m *costs.SessionMetrics) *session.SessionAnalytics {
	var span time.Duration
	if !m.FirstEventAt.IsZero() && !m.LastEventAt.IsZero() && m.LastEventAt.After(m.FirstEventAt) {
		span = m.LastEventAt.Sub(m.FirstEventAt)
	}
	model := ""
	if len(m.Models) == 1 {
		for k := range m.Models {
			model = k
		}
	}
	return &session.SessionAnalytics{
		Model:            model,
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

// renderHeader renders the panel header without session metadata.
func (p *AnalyticsPanel) renderHeader() string {
	return p.renderHeaderFor(nil)
}

// renderHeaderFor renders the panel header with optional model and effort metadata.
func (p *AnalyticsPanel) renderHeaderFor(a *session.SessionAnalytics) string {
	headerStyle := lipgloss.NewStyle().Foreground(ColorCyan).Bold(true)
	modelStyle := lipgloss.NewStyle().Foreground(ColorAccent)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	titleLine := headerStyle.Render("📊 Session Analytics")
	if model, effort := displayModelAndEffort(a); model != "" {
		meta := modelStyle.Render(model)
		if effort != "" {
			meta += dimStyle.Render(" · " + effort)
		}
		titleLine += "  " + meta
	}
	if p.width > 0 && lipgloss.Width(titleLine) > p.width {
		titleLine = truncateDisplay(titleLine, p.width, "…")
	}

	lineLen := 40
	if p.width > 0 {
		lineLen = min(p.width, 40)
	}

	return titleLine + "\n" + strings.Repeat("─", lineLen)
}

func displayModelAndEffort(a *session.SessionAnalytics) (model, effort string) {
	if a == nil {
		return "", ""
	}
	rawModel := strings.TrimSpace(a.Model)
	base, suffixEffort := costs.SplitEffortSuffix(rawModel)
	effort = strings.TrimSpace(a.Effort)
	if effort == "" {
		effort = suffixEffort
	}
	return base, effort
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
	return p.renderOccupancyBarWithPeak(u, 0)
}

func (p *AnalyticsPanel) renderOccupancyBarWithPeak(u ctxinspect.Occupancy, peakTokens int) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)
	label := labelStyle.Render("Context")

	const (
		defaultBarWidth = 20
		minBarWidth     = 8
	)

	if !u.Known {
		var note string
		if u.OverLimit {
			note = lipgloss.NewStyle().Foreground(ColorRed).Bold(true).Render(
				fmt.Sprintf("%s over the %s window (%s) — window unknown",
					ctxtext.TokenAmount(u.Used), ctxtext.TokenAmount(u.Window.Tokens), u.Window.Source))
		} else {
			note = dimStyle.Render("window unknown — " + ctxtext.WindowRemedy())
		}
		barWidth := defaultBarWidth
		if p.width > 0 {
			fixed := lipgloss.Width(label) + 3 + lipgloss.Width(note) // " [" + "] "
			if avail := p.width - fixed; avail < barWidth {
				barWidth = max(minBarWidth, avail)
			}
		}
		bar := dimStyle.Render(strings.Repeat("·", barWidth))
		line := fmt.Sprintf("%s [%s] %s", label, bar, note)
		if p.width > 0 && lipgloss.Width(line) > p.width {
			return truncateDisplay(line, p.width, "…")
		}
		return line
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
	percentStyle := lipgloss.NewStyle().Foreground(barColor).Bold(true)

	percentStr := fmt.Sprintf("%.1f%%", percent)
	if u.Inferred {
		percentStr = "≈" + percentStr
	}
	renderedPct := percentStyle.Render(percentStr)

	// Build candidate detail suffixes from richest to leanest so narrow
	// previews shed secondary context cleanly before truncating.
	var candidates []string
	tokenPair := ""
	if u.Used > 0 && u.Window.Tokens > 0 {
		tokenPair = fmt.Sprintf("%s/%s", formatCompactTokenAmount(u.Used), formatCompactTokenAmount(u.Window.Tokens))
	}
	peakPart := ""
	if peakTokens > u.Used && peakTokens > 0 {
		peakPart = fmt.Sprintf("peak %s", formatCompactTokenAmount(peakTokens))
	}
	addCandidate := func(parts ...string) {
		var nonEmpty []string
		for _, s := range parts {
			if s != "" {
				nonEmpty = append(nonEmpty, s)
			}
		}
		if len(nonEmpty) == 0 {
			return
		}
		cand := " " + dimStyle.Render("("+strings.Join(nonEmpty, " · ")+")")
		for _, existing := range candidates {
			if existing == cand {
				return
			}
		}
		candidates = append(candidates, cand)
	}
	if u.Inferred {
		addCandidate(tokenPair, peakPart, "inferred")
	}
	addCandidate(tokenPair, peakPart)
	addCandidate(tokenPair)
	candidates = append(candidates, "")

	fixedPrefix := lipgloss.Width(label) + 3 + lipgloss.Width(renderedPct) // " [" + "] "
	chosenDetail := candidates[0]
	barWidth := defaultBarWidth
	if p.width > 0 {
		chosenDetail = ""
		for _, cand := range candidates {
			if fixedPrefix+minBarWidth+lipgloss.Width(cand) <= p.width {
				chosenDetail = cand
				break
			}
		}
		avail := p.width - fixedPrefix - lipgloss.Width(chosenDetail)
		switch {
		case avail >= defaultBarWidth:
			barWidth = defaultBarWidth
		case avail >= 4:
			barWidth = avail
		default:
			barWidth = max(1, avail)
		}
	}

	filledWidth := int(percent / 100 * float64(barWidth))
	if filledWidth > barWidth {
		filledWidth = barWidth
	}
	bar := barStyle.Render(strings.Repeat("█", filledWidth)) +
		dimStyle.Render(strings.Repeat("░", barWidth-filledWidth))

	line := fmt.Sprintf("%s [%s] %s%s", label, bar, renderedPct, chosenDetail)
	if p.width > 0 && lipgloss.Width(line) > p.width {
		return truncateDisplay(line, p.width, "…")
	}
	return line
}

func (p *AnalyticsPanel) renderSpendLine(a *session.SessionAnalytics, hasTranscript bool) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	costStyle := lipgloss.NewStyle().Foreground(ColorGreen).Bold(true)
	cacheStyle := lipgloss.NewStyle().Foreground(ColorAccent)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	var costMicro int64
	hasCost := false
	if p.costMetrics != nil && p.costMetrics.CostMicrodollars > 0 {
		costMicro = p.costMetrics.CostMicrodollars
		hasCost = true
	} else if hasTranscript {
		est := a.EstimatedCost
		if est == 0 && supportsDefaultSonnetEstimate(a.Model) && a.TotalTokens() > 0 {
			est = a.CalculateCost("default")
		}
		if est > 0 {
			costMicro = int64(est * 1_000_000)
			hasCost = true
		}
	}

	hasChildren := p.childrenCount > 0 && p.childrenCostMicro > 0
	hitRate := cacheHitRateFor(a, p.costMetrics)
	hasCache := hitRate > 0

	if !hasCost && !hasChildren && !hasCache {
		return ""
	}

	build := func(compactChildren bool) string {
		var parts []string
		if hasCost || hasChildren {
			var costPart strings.Builder
			if hasCost {
				costPart.WriteString(costStyle.Render(formatSpendUSD(costMicro)))
			}
			if hasChildren {
				if hasCost {
					costPart.WriteString(" ")
				}
				childWord := "children"
				if p.childrenCount == 1 {
					childWord = "child"
				}
				childCountText := fmt.Sprintf("%d %s", p.childrenCount, childWord)
				if compactChildren {
					childCountText = fmt.Sprintf("%dch", p.childrenCount)
				}
				costPart.WriteString(dimStyle.Render("("))
				costPart.WriteString(costStyle.Render("+" + formatSpendUSD(p.childrenCostMicro)))
				costPart.WriteString(dimStyle.Render(" · " + childCountText + ")"))
			}
			parts = append(parts, costPart.String())
		}
		if hasCache {
			parts = append(parts, dimStyle.Render("cache ")+cacheStyle.Render(fmt.Sprintf("%.0f%%", hitRate*100)))
		}
		return labelStyle.Render("Spend  ") + " " + strings.Join(parts, dimStyle.Render(" · "))
	}

	line := build(false)
	if p.width > 0 && lipgloss.Width(line) > p.width && hasChildren {
		line = build(true)
	}
	if p.width > 0 && lipgloss.Width(line) > p.width {
		return truncateDisplay(line, p.width, "…")
	}
	return line
}

func (p *AnalyticsPanel) renderPaceLine(a *session.SessionAnalytics) string {
	labelStyle := lipgloss.NewStyle().Foreground(ColorText).Bold(true)
	valueStyle := lipgloss.NewStyle().Foreground(ColorText)
	dimStyle := lipgloss.NewStyle().Foreground(ColorTextDim)

	hasTurns := a.TotalTurns > 0
	hasAvg := a.TotalTurns > 0 && a.Duration > 0
	hasActive := !a.LastActive.IsZero()
	if !hasTurns && !hasAvg && !hasActive {
		return ""
	}

	build := func(compactActive bool) string {
		var parts []string
		if hasTurns {
			turnWord := "turns"
			if a.TotalTurns == 1 {
				turnWord = "turn"
			}
			parts = append(parts, valueStyle.Render(fmt.Sprintf("%d %s", a.TotalTurns, turnWord)))
		}
		if hasAvg {
			avg := a.Duration / time.Duration(a.TotalTurns)
			if avgStr := formatCompactDuration(avg); avgStr != "" {
				parts = append(parts, dimStyle.Render("avg ")+valueStyle.Render(avgStr))
			}
		}
		if hasActive {
			rel := humanizeSince(p.nowTime().Sub(a.LastActive))
			if compactActive {
				parts = append(parts, dimStyle.Render(rel))
			} else {
				parts = append(parts, dimStyle.Render("active "+rel))
			}
		}
		return labelStyle.Render("Pace   ") + " " + strings.Join(parts, dimStyle.Render(" · "))
	}

	line := build(false)
	if p.width > 0 && lipgloss.Width(line) > p.width && hasActive {
		line = build(true)
	}
	if p.width > 0 && lipgloss.Width(line) > p.width {
		return truncateDisplay(line, p.width, "…")
	}
	return line
}

func cacheHitRateFor(a *session.SessionAnalytics, m *costs.SessionMetrics) float64 {
	if a != nil && a.CacheReadTokens > 0 {
		nonCachedInput := a.InputTokens
		cacheWrite := a.CacheWriteTokens
		if a.CacheIncludedInInput {
			nonCachedInput = max(a.InputTokens-a.CacheReadTokens, 0)
			cacheWrite = 0
		}
		return costs.CacheHitRate(int64(nonCachedInput), int64(a.CacheReadTokens), int64(cacheWrite))
	}
	if m != nil {
		return m.CacheHitRate()
	}
	return 0
}

func formatCompactTokenAmount(n int) string {
	s := ctxtext.TokenAmount(n)
	s = strings.Replace(s, ".0M", "M", 1)
	s = strings.Replace(s, ".0k", "k", 1)
	return s
}

func formatSpendUSD(microdollars int64) string {
	if microdollars > 0 && microdollars < 10_000 {
		return fmt.Sprintf("$%.4f", float64(microdollars)/1_000_000)
	}
	return costs.FormatUSD(microdollars)
}

func formatCompactDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		return "<1s"
	}
	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60
	seconds := int(d.Seconds()) % 60
	if hours > 0 {
		if minutes > 0 {
			return fmt.Sprintf("%dh %dm", hours, minutes)
		}
		return fmt.Sprintf("%dh", hours)
	}
	if minutes > 0 {
		if seconds > 0 {
			return fmt.Sprintf("%dm %ds", minutes, seconds)
		}
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%ds", seconds)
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
