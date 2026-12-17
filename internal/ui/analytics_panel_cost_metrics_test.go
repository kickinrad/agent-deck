package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/charmbracelet/x/ansi"
)

func TestAnalyticsPanel_CodexAndAntigravityCostMetrics(t *testing.T) {
	start := time.Date(2026, 4, 10, 14, 0, 0, 0, time.UTC)
	metrics := &costs.SessionMetrics{
		SessionID:        "codex-1",
		CostMicrodollars: 3_750_000, // $3.75
		InputTokens:      20_000,
		OutputTokens:     5_000,
		CacheReadTokens:  80_000,
		CacheWriteTokens: 0,
		EventCount:       4,
		FirstEventAt:     start,
		LastEventAt:      start.Add(8 * time.Minute),
		Models: map[string]int64{
			"gpt-5-mini":  500_000,   // $0.50
			"gpt-5-codex": 2_750_000, // $2.75
			"o3-mini":     500_000,   // $0.50 (tie with gpt-5-mini -> alphabetical)
		},
	}

	t.Run("cost_only_all_sections", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(70, 30)
		panel.SetDisplaySettings(allSectionsEnabled())
		panel.SetCostMetrics(metrics, 1_250_000, 2)

		view := ansi.Strip(panel.View())

		// Must not invent a context window bar for Codex/Antigravity.
		if strings.Contains(view, "Context [") {
			t.Errorf("cost-only view should not render a context window bar, got:\n%s", view)
		}

		// Cache hit rate: 80000 / (20000 + 80000 + 0) = 80.0%.
		for _, want := range []string{
			"Session Analytics",
			"Tokens",
			"20,000",
			"5,000",
			"Cache Hit: 80.0%",
			"Total: 105,000",
			"Duration: 8m 0s",
			"Turns: 4",
			"Avg Turn: 2m 0s",
			"Total: $3.75",
			"Children (2): +$1.25",
		} {
			if !strings.Contains(view, want) {
				t.Errorf("view missing %q; got:\n%s", want, view)
			}
		}

		// Models sorted descending by cost, tie-broken alphabetically.
		idxCodex := strings.Index(view, "gpt-5-codex: $2.75")
		idxMini := strings.Index(view, "gpt-5-mini: $0.50")
		idxO3 := strings.Index(view, "o3-mini: $0.50")
		if idxCodex < 0 || idxMini < 0 || idxO3 < 0 {
			t.Fatalf("missing model breakdown lines in:\n%s", view)
		}
		if !(idxCodex < idxMini && idxMini < idxO3) {
			t.Errorf("expected model order gpt-5-codex < gpt-5-mini < o3-mini, got indices %d, %d, %d", idxCodex, idxMini, idxO3)
		}
	})

	t.Run("cost_only_default_settings_shows_summary", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(70, 20)
		panel.SetCostMetrics(metrics, 1_250_000, 2)

		view := ansi.Strip(panel.View())
		for _, want := range []string{
			"Usage",
			"Cost: $3.75",
			"Children (2): +$1.25",
			"Tokens: 105,000",
			"Cache Hit: 80.0%",
		} {
			if !strings.Contains(view, want) {
				t.Errorf("default cost-only summary missing %q; got:\n%s", want, view)
			}
		}
	})

	t.Run("empty_cost_metrics_shows_no_usage_yet", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(60, 20)
		panel.SetCostMetrics(&costs.SessionMetrics{SessionID: "codex-empty"}, 0, 0)

		view := ansi.Strip(panel.View())
		if !strings.Contains(view, "(No usage data yet)") {
			t.Errorf("expected '(No usage data yet)' in empty view, got:\n%s", view)
		}
	})

	t.Run("claude_overrides_stale_sonnet_fallback_and_shows_metrics", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(70, 30)
		panel.SetDisplaySettings(allSectionsEnabled())
		panel.SetAnalytics(&session.SessionAnalytics{
			InputTokens:     10_000,
			OutputTokens:    2_000,
			CacheReadTokens: 30_000,
			TotalTurns:      5,
			Duration:        10 * time.Minute,
		})
		panel.SetCostMetrics(&costs.SessionMetrics{
			SessionID:        "claude-1",
			CostMicrodollars: 4_200_000, // $4.20 real priced cost
			EventCount:       5,
			Models: map[string]int64{
				"claude-haiku-4-5": 200_000,
				"claude-opus-4-6":  4_000_000,
			},
		}, 750_000, 1)

		view := ansi.Strip(panel.View())

		for _, want := range []string{
			"Cache Hit: 75.0%",
			"Avg Turn: 2m 0s",
			"Total: $4.20",
			"claude-opus-4-6: $4.00",
			"claude-haiku-4-5: $0.20",
			"Children (1): +$0.75",
		} {
			if !strings.Contains(view, want) {
				t.Errorf("Claude view missing %q; got:\n%s", want, view)
			}
		}
		if strings.Contains(view, "Estimated:") {
			t.Errorf("Claude view should prefer real priced cost over stale Estimated fallback; got:\n%s", view)
		}
		if strings.Index(view, "claude-opus-4-6") > strings.Index(view, "claude-haiku-4-5") {
			t.Errorf("expected claude-opus-4-6 before claude-haiku-4-5 in:\n%s", view)
		}
	})
}
