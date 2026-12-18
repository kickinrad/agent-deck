package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/ctxinspect/ctxtext"
	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func buildCLIFixtures(t *testing.T, now time.Time) []struct {
	name      string
	setup     func(p *AnalyticsPanel)
	wantTitle []string
	noTitle   []string
	wantLines []string
	noLines   []string
} {
	t.Helper()
	t.Setenv(ctxtext.WindowEnvVar, "")

	dir := t.TempDir()
	t1 := now.Add(-15 * time.Minute).UTC().Format(time.RFC3339)
	t2 := now.Add(-1 * time.Minute).UTC().Format(time.RFC3339)

	// 1. Claude fixture (JSONL): peak 610k on turn 1, current 421k on turn 2, no effort field.
	claudePath := filepath.Join(dir, "claude.jsonl")
	claudeJSONL := strings.Join([]string{
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"model":"claude-opus-4-6","usage":{"input_tokens":10000,"cache_creation_input_tokens":100000,"cache_read_input_tokens":500000,"output_tokens":1500},"content":[{"type":"tool_use","name":"Read"}]}}`, t1),
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"model":"claude-opus-4-6","usage":{"input_tokens":11000,"cache_creation_input_tokens":10000,"cache_read_input_tokens":400000,"output_tokens":1200},"content":[{"type":"tool_use","name":"Edit"}]}}`, t2),
	}, "\n") + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeJSONL), 0o600); err != nil {
		t.Fatalf("write claude fixture: %v", err)
	}
	claudeAnalytics, err := session.ParseSessionJSONL(claudePath)
	if err != nil {
		t.Fatalf("ParseSessionJSONL: %v", err)
	}

	// 2. Codex fixture (rollout JSONL): established 272k window, effort recorded in turn_context.
	codexPath := filepath.Join(dir, "codex.jsonl")
	codexJSONL := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"codex-sess","model":"gpt-5-codex"}}`, t1),
		fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-5-codex","effort":"high"}}`, t1),
		fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":272000,"total_token_usage":{"input_tokens":180000,"cached_input_tokens":150000,"cache_write_input_tokens":0,"output_tokens":1200},"last_token_usage":{"input_tokens":180000,"cached_input_tokens":150000,"cache_write_input_tokens":0,"output_tokens":1200}}}}`, t1),
		fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":272000,"total_token_usage":{"input_tokens":316000,"cached_input_tokens":270000,"cache_write_input_tokens":0,"output_tokens":2600},"last_token_usage":{"input_tokens":136000,"cached_input_tokens":120000,"cache_write_input_tokens":0,"output_tokens":1400}}}}`, t2),
	}, "\n") + "\n"
	if err := os.WriteFile(codexPath, []byte(codexJSONL), 0o600); err != nil {
		t.Fatalf("write codex fixture: %v", err)
	}
	codexAnalytics, err := session.ParseCodexAnalytics(codexPath)
	if err != nil {
		t.Fatalf("ParseCodexAnalytics: %v", err)
	}

	// 3. Antigravity fixture (transcript.jsonl): effort encoded as model suffix.
	agyPath := filepath.Join(dir, "agy.jsonl")
	agyJSONL := strings.Join([]string{
		fmt.Sprintf(`{"type":"PLANNER_RESPONSE","created_at":%q,"model":"gemini-4-neon-medium","input_tokens":60000,"cache_read_tokens":550000,"output_tokens":1400,"tool_calls":[{"name":"read_file"}]}`, t1),
		fmt.Sprintf(`{"type":"PLANNER_RESPONSE","created_at":%q,"model":"gemini-4-neon-medium","input_tokens":41000,"cache_read_tokens":380000,"output_tokens":1100,"tool_calls":[{"name":"edit_file"}]}`, t2),
	}, "\n") + "\n"
	if err := os.WriteFile(agyPath, []byte(agyJSONL), 0o600); err != nil {
		t.Fatalf("write antigravity fixture: %v", err)
	}
	agyAnalytics, err := session.ParseAntigravityAnalytics(agyPath)
	if err != nil {
		t.Fatalf("ParseAntigravityAnalytics: %v", err)
	}

	// 4. Gemini fixture (session JSON): parsed via UpdateGeminiAnalyticsFromDisk.
	t.Setenv("HOME", dir)
	geminiProject := filepath.Join(dir, "proj")
	if err := os.MkdirAll(geminiProject, 0o755); err != nil {
		t.Fatalf("mkdir gemini project: %v", err)
	}
	geminiSessionsDir := session.GetGeminiSessionsDir(geminiProject)
	if err := os.MkdirAll(geminiSessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir gemini sessions dir: %v", err)
	}
	geminiSessionID := "abcd1234-1111-2222-3333-444444444444"
	geminiJSON := fmt.Sprintf(`{
  "sessionId": %q,
  "startTime": %q,
  "lastUpdated": %q,
  "messages": [
    {"type": "user", "content": "hi", "tokens": {"input": 0, "output": 0}},
    {"type": "gemini", "content": "one", "model": "gemini-2.5-pro", "tokens": {"input": 500000, "output": 1000, "cached": 400000, "thoughts": 500, "tool": 0, "total": 501500}},
    {"type": "user", "content": "next", "tokens": {"input": 0, "output": 0}},
    {"type": "gemini", "content": "two", "model": "gemini-2.5-pro", "tokens": {"input": 300000, "output": 800, "cached": 240000, "thoughts": 300, "tool": 0, "total": 301100}}
  ]
}`, geminiSessionID, t1, t2)
	geminiFile := filepath.Join(geminiSessionsDir, "session-2026-12-17T10-00-abcd1234.json")
	if err := os.WriteFile(geminiFile, []byte(geminiJSON), 0o600); err != nil {
		t.Fatalf("write gemini fixture: %v", err)
	}
	geminiAnalytics := &session.GeminiSessionAnalytics{}
	if err := session.UpdateGeminiAnalyticsFromDisk(geminiProject, geminiSessionID, geminiAnalytics); err != nil {
		t.Fatalf("UpdateGeminiAnalyticsFromDisk: %v", err)
	}

	return []struct {
		name      string
		setup     func(p *AnalyticsPanel)
		wantTitle []string
		noTitle   []string
		wantLines []string
		noLines   []string
	}{
		{
			name: "claude",
			setup: func(p *AnalyticsPanel) {
				p.SetAnalytics(claudeAnalytics)
				p.SetCostMetrics(&costs.SessionMetrics{
					SessionID:        "claude-1",
					CostMicrodollars: 2_450_000,
					EventCount:       2,
				}, 650_000, 1)
			},
			wantTitle: []string{"Session Analytics", "claude-opus-4-6"},
			noTitle:   []string{"·"},
			wantLines: []string{
				"Context [",
				"≈42.1%",
				"421k/1M",
				"peak 610k",
				"Spend",
				"$2.45",
				"+$0.65 · 1 child",
				"cache 87%",
				"Pace",
				"2 turns",
				"avg 7m",
				"active 1m ago",
			},
			noLines: []string{"Tools", "/hr"},
		},
		{
			name: "codex",
			setup: func(p *AnalyticsPanel) {
				p.SetAnalytics(codexAnalytics)
				p.SetCostMetrics(&costs.SessionMetrics{
					SessionID:        "codex-1",
					CostMicrodollars: 1_120_000,
					EventCount:       2,
				}, 0, 0)
			},
			wantTitle: []string{"Session Analytics", "gpt-5-codex · high"},
			wantLines: []string{
				"Context [",
				"50.0%",
				"136k/272k",
				"peak 180k",
				"Spend",
				"$1.12",
				"cache 85%",
				"Pace",
				"2 turns",
				"avg 7m",
				"active 1m ago",
			},
			noLines: []string{"≈", "inferred", "children", "Tools", "/hr"},
		},
		{
			name: "antigravity",
			setup: func(p *AnalyticsPanel) {
				p.SetAnalytics(agyAnalytics)
				p.SetCostMetrics(&costs.SessionMetrics{
					SessionID:        "agy-1",
					CostMicrodollars: 1_840_000,
					EventCount:       2,
				}, 920_000, 2)
			},
			wantTitle: []string{"Session Analytics", "gemini-4-neon · medium"},
			noTitle:   []string{"gemini-4-neon-medium"},
			wantLines: []string{
				"Context [",
				"≈42.1%",
				"421k/1M",
				"peak 610k",
				"Spend",
				"$1.84",
				"+$0.92 · 2 children",
				"cache 90%",
				"Pace",
				"2 turns",
				"avg 7m",
				"active 1m ago",
			},
			noLines: []string{"Tools", "/hr"},
		},
		{
			name: "gemini",
			setup: func(p *AnalyticsPanel) {
				p.SetGeminiAnalytics(geminiAnalytics)
				p.SetCostMetrics(&costs.SessionMetrics{
					SessionID:        "gemini-1",
					CostMicrodollars: 840_000,
					EventCount:       2,
				}, 0, 0)
			},
			wantTitle: []string{"Session Analytics", "gemini-2.5-pro"},
			noTitle:   []string{"·"},
			wantLines: []string{
				"Context [",
				"≈30.0%",
				"300k/1M",
				"peak 500k",
				"Spend",
				"$0.84",
				"cache 80%",
				"Pace",
				"2 turns",
				"avg 7m",
				"active 1m ago",
			},
			noLines: []string{"Tools", "/hr"},
		},
	}
}

func TestAnalyticsPanel_ThreeLinesDefaultPerCLI(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fixtures := buildCLIFixtures(t, now)

	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			panel := NewAnalyticsPanel()
			panel.now = func() time.Time { return now }
			panel.SetSize(80, 20)
			tc.setup(panel)

			view := ansi.Strip(panel.View())
			lines := strings.Split(strings.TrimRight(view, "\n"), "\n")
			if len(lines) < 4 {
				t.Fatalf("%s: expected header + 3 data lines, got %d lines:\n%s", tc.name, len(lines), view)
			}

			header := lines[0]
			for _, want := range tc.wantTitle {
				if !strings.Contains(header, want) {
					t.Errorf("%s header %q missing %q", tc.name, header, want)
				}
			}
			for _, forbid := range tc.noTitle {
				if strings.Contains(header, forbid) {
					t.Errorf("%s header %q must not contain %q", tc.name, header, forbid)
				}
			}

			for _, want := range tc.wantLines {
				if !strings.Contains(view, want) {
					t.Errorf("%s view missing %q;\ngot:\n%s", tc.name, want, view)
				}
			}
			for _, forbid := range tc.noLines {
				if strings.Contains(view, forbid) {
					t.Errorf("%s view must not contain %q;\ngot:\n%s", tc.name, forbid, view)
				}
			}
		})
	}
}

func TestAnalyticsPanel_ThreeLinesNarrowWidthNoWrap(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	fixtures := buildCLIFixtures(t, now)

	for _, width := range []int{36, 44, 52} {
		for _, tc := range fixtures {
			t.Run(fmt.Sprintf("%s_w%d", tc.name, width), func(t *testing.T) {
				panel := NewAnalyticsPanel()
				panel.now = func() time.Time { return now }
				panel.SetSize(width, 20)
				tc.setup(panel)

				raw := panel.View()
				for i, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("line %d exceeds width %d (got %d): %q", i, width, w, ansi.Strip(line))
					}
				}
				plain := ansi.Strip(raw)
				for _, label := range []string{"Context", "Spend", "Pace"} {
					if !strings.Contains(plain, label) {
						t.Errorf("narrow width %d view missing %q:\n%s", width, label, plain)
					}
				}
			})
		}
	}
}

func TestAnalyticsPanel_MissingValuesOmittedNeverZeroOrGuessed(t *testing.T) {
	t.Setenv(ctxtext.WindowEnvVar, "")

	t.Run("no_cost_no_cache_no_effort_no_duration_no_last_active", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(72, 20)
		panel.SetAnalytics(&session.SessionAnalytics{
			Model:                 "gpt-5-codex",
			ReportedContextWindow: 272_000,
			CurrentContextTokens:  68_000,
			PeakContextTokens:     68_000,
			InputTokens:           68_000,
			OutputTokens:          1_000,
			TotalTurns:            3,
		})

		view := ansi.Strip(panel.View())
		if !strings.Contains(view, "Context [") || !strings.Contains(view, "25.0%") {
			t.Errorf("expected context line, got:\n%s", view)
		}
		if strings.Contains(view, "peak ") {
			t.Errorf("peak equals current; must not repeat peak, got:\n%s", view)
		}
		if strings.Contains(view, "Spend") || strings.Contains(view, "$0") || strings.Contains(view, "cache 0%") {
			t.Errorf("missing cost and cache must omit Spend line, got:\n%s", view)
		}
		if !strings.Contains(view, "Pace") || !strings.Contains(view, "3 turns") {
			t.Errorf("expected Pace with 3 turns, got:\n%s", view)
		}
		if strings.Contains(view, "avg ") || strings.Contains(view, "active ") {
			t.Errorf("missing duration and last_active must be omitted, got:\n%s", view)
		}
		if strings.Contains(strings.Split(view, "\n")[0], "·") {
			t.Errorf("missing effort must not leave dangling separator in header:\n%s", view)
		}
	})

	t.Run("cache_without_cost_shows_only_cache_on_spend", func(t *testing.T) {
		panel := NewAnalyticsPanel()
		panel.SetSize(72, 20)
		panel.SetAnalytics(&session.SessionAnalytics{
			Model:                 "gpt-5-codex",
			ReportedContextWindow: 272_000,
			CurrentContextTokens:  100_000,
			InputTokens:           25_000,
			CacheReadTokens:       75_000,
		})

		view := ansi.Strip(panel.View())
		if !strings.Contains(view, "Spend") || !strings.Contains(view, "cache 75%") {
			t.Errorf("expected Spend with cache 75%%, got:\n%s", view)
		}
		if strings.Contains(view, "$") {
			t.Errorf("missing cost must not print a dollar amount, got:\n%s", view)
		}
		if strings.Contains(view, "Pace") {
			t.Errorf("missing turns/duration/last_active must omit Pace line, got:\n%s", view)
		}
	})

	t.Run("show_settings_can_hide_individual_default_lines", func(t *testing.T) {
		f := false
		panel := NewAnalyticsPanel()
		panel.SetSize(72, 20)
		panel.SetDisplaySettings(session.AnalyticsDisplaySettings{
			ShowContextBar:  &f,
			ShowCost:        &f,
			ShowSessionInfo: &f,
		})
		panel.SetAnalytics(&session.SessionAnalytics{
			Model:                 "gpt-5-codex",
			ReportedContextWindow: 272_000,
			CurrentContextTokens:  68_000,
			InputTokens:           20_000,
			CacheReadTokens:       80_000,
			TotalTurns:            4,
			Duration:              8 * time.Minute,
		})
		panel.SetCostMetrics(&costs.SessionMetrics{
			SessionID:        "codex-hide",
			CostMicrodollars: 1_000_000,
			EventCount:       4,
		}, 0, 0)

		view := ansi.Strip(panel.View())
		for _, hidden := range []string{"Context [", "Spend", "Pace"} {
			if strings.Contains(view, hidden) {
				t.Errorf("explicitly disabled settings must hide %q, got:\n%s", hidden, view)
			}
		}
		if !strings.Contains(view, "Analytics available") {
			t.Errorf("all sections disabled should show minimal hint, got:\n%s", view)
		}
	})
}
