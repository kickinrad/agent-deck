package ui

import (
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/charmbracelet/x/ansi"
)

func TestCostDashboard_CacheHitRate(t *testing.T) {
	d := costDashboard{
		width:  100,
		height: 40,
		today:  costs.CostSummary{TotalInputTokens: 25_000, TotalOutputTokens: 10_000, TotalCacheReadTokens: 75_000},
	}
	if view := ansi.Strip(d.View()); !strings.Contains(view, "Cache Hit: 75.0%") {
		t.Errorf("expected 'Cache Hit: 75.0%%' in dashboard view, got:\n%s", view)
	}

	// Without prompt tokens there is no rate to show.
	empty := costDashboard{width: 100, height: 40, today: costs.CostSummary{TotalOutputTokens: 10}}
	if strings.Contains(ansi.Strip(empty.View()), "Cache Hit:") {
		t.Errorf("expected no Cache Hit when prompt tokens are 0")
	}
}
