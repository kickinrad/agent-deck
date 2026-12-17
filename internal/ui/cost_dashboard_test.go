package ui

import (
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/charmbracelet/x/ansi"
)

func TestCostDashboard_ModelsSortedDescending(t *testing.T) {
	d := costDashboard{
		width:  100,
		height: 40,
		today: costs.CostSummary{
			TotalCostMicrodollars: 6_000_000,
			TotalInputTokens:      25_000,
			TotalOutputTokens:     10_000,
			TotalCacheReadTokens:  75_000,
			TotalCacheWriteTokens: 0,
		},
		byModel: map[string]int64{
			"model-z-low":  500_000,
			"model-b-tie":  1_500_000,
			"model-a-tie":  1_500_000,
			"model-top":    2_500_000,
			"model-middle": 1_000_000,
		},
	}

	wantOrder := []string{
		"model-top",
		"model-a-tie",
		"model-b-tie",
		"model-middle",
		"model-z-low",
	}

	// Render repeatedly to ensure map iteration order cannot affect output.
	for i := 0; i < 20; i++ {
		view := ansi.Strip(d.View())

		if !strings.Contains(view, "Cache Hit: 75.0%") {
			t.Fatalf("expected 'Cache Hit: 75.0%%' in dashboard view, got:\n%s", view)
		}

		prevIdx := -1
		for _, model := range wantOrder {
			idx := strings.Index(view, model)
			if idx < 0 {
				t.Fatalf("model %q missing from dashboard view:\n%s", model, view)
			}
			if idx <= prevIdx {
				t.Fatalf("iteration %d: expected %q after previous model (idx %d <= %d)\n%s", i, model, idx, prevIdx, view)
			}
			prevIdx = idx
		}
	}

	// When prompt tokens are zero, Cache Hit should not be rendered.
	empty := costDashboard{width: 100, height: 40}
	if strings.Contains(ansi.Strip(empty.View()), "Cache Hit:") {
		t.Errorf("expected no Cache Hit when prompt tokens are 0")
	}
}
