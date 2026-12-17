package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/ctxinspect"
	"github.com/asheshgoplani/agent-deck/internal/ctxinspect/ctxtext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAntigravityAnalytics(t *testing.T) {
	t.Setenv(ctxtext.WindowEnvVar, "")

	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	lines := []string{
		`{"type":"USER_INPUT","created_at":"2026-08-01T10:00:00Z","text":"hello"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-08-01T10:00:05Z","model":"gemini-4-neon-medium","input_tokens":50000,"cache_read_tokens":250000,"output_tokens":1200,"tool_calls":[{"name":"read_file"},{"name":"run_command"}]}`,
		`{"type":"TOOL_RESULT","created_at":"2026-08-01T10:00:10Z"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-08-01T10:05:05Z","model":"gemini-4-neon-medium","input_tokens":10000,"cache_read_tokens":140000,"output_tokens":800,"tool_calls":[{"name":"read_file"},{"name":"edit_file"}]}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-08-01T10:06:00Z","model":"gemini-4-neon-medium"`, // partial trailing line mid-write
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))

	a, err := ParseAntigravityAnalytics(path)
	require.NoError(t, err)

	assert.Equal(t, "gemini-4-neon-medium", a.Model)
	assert.Equal(t, 60000, a.InputTokens)
	assert.Equal(t, 2000, a.OutputTokens)
	assert.Equal(t, 390000, a.CacheReadTokens)
	assert.Equal(t, 150000, a.CurrentContextTokens)
	assert.Equal(t, 300000, a.PeakContextTokens)
	assert.Equal(t, 2, a.TotalTurns)
	assert.Equal(t, 5*time.Minute, a.Duration)

	toolMap := make(map[string]int, len(a.ToolCalls))
	for _, tc := range a.ToolCalls {
		toolMap[tc.Name] = tc.Count
	}
	assert.Equal(t, map[string]int{
		"read_file":   2,
		"run_command": 1,
		"edit_file":   1,
	}, toolMap)

	w := a.ContextWindow()
	assert.Equal(t, 1_000_000, w.Tokens)
	assert.Equal(t, ctxinspect.WindowModelDefault, w.Source)
	assert.InDelta(t, 15.0, a.ContextUsage().Percent, 0.01)

	// Claude model with Antigravity effort suffix resolves via effort stripping to 1M window.
	claudePath := filepath.Join(dir, "claude_transcript.jsonl")
	claudeLines := []string{
		`{"type":"PLANNER_RESPONSE","created_at":"2026-08-01T11:00:00Z","model":"claude-opus-4-6-high","input_tokens":100000,"cache_read_tokens":400000,"output_tokens":500}`,
	}
	require.NoError(t, os.WriteFile(claudePath, []byte(strings.Join(claudeLines, "\n")+"\n"), 0o600))

	ca, err := ParseAntigravityAnalytics(claudePath)
	require.NoError(t, err)

	cw := ca.ContextWindow()
	assert.Equal(t, 1_000_000, cw.Tokens)
	assert.Equal(t, ctxinspect.WindowModelDefault, cw.Source)
	assert.InDelta(t, 50.0, ca.ContextUsage().Percent, 0.01)
}

func TestParseCodexAnalytics(t *testing.T) {
	t.Setenv(ctxtext.WindowEnvVar, "")

	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	lines := []string{
		`{"timestamp":"2026-08-01T12:00:00Z","type":"session_meta","payload":{"id":"sess-1","model":"gpt-5-codex"}}`,
		`{"timestamp":"2026-08-01T12:00:01Z","type":"turn_context","payload":{"model":"o4-codex"}}`,
		`{"timestamp":"2026-08-01T12:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":272000,"total_token_usage":{"input_tokens":50000,"cached_input_tokens":30000,"cache_write_input_tokens":5000,"output_tokens":1000},"last_token_usage":{"input_tokens":50000,"cached_input_tokens":30000,"cache_write_input_tokens":5000,"output_tokens":1000}}}}`,
		// Repeated token_count with unchanged total_token_usage (rate-limit refresh) must be deduplicated.
		`{"timestamp":"2026-08-01T12:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":272000,"total_token_usage":{"input_tokens":50000,"cached_input_tokens":30000,"cache_write_input_tokens":5000,"output_tokens":1000},"last_token_usage":{"input_tokens":50000,"cached_input_tokens":30000,"cache_write_input_tokens":5000,"output_tokens":1000}}}}`,
		`{"timestamp":"2026-08-01T12:00:10Z","type":"response_item","payload":{"type":"function_call","name":"exec_command"}}`,
		`{"timestamp":"2026-08-01T12:00:12Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch"}}`,
		`{"timestamp":"2026-08-01T12:00:14Z","type":"response_item","payload":{"type":"local_shell_call"}}`,
		`{"timestamp":"2026-08-01T12:02:05Z","type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":272000,"total_token_usage":{"input_tokens":118000,"cached_input_tokens":90000,"cache_write_input_tokens":5000,"output_tokens":2500},"last_token_usage":{"input_tokens":68000,"cached_input_tokens":60000,"cache_write_input_tokens":0,"output_tokens":1500}}}}`,
		`{"timestamp":"2026-08-01T12:02:10Z","type":"response_item","payload":{"type":"function_call","name":"exec_command"}}`,
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))

	a, err := ParseCodexAnalytics(path)
	require.NoError(t, err)

	assert.Equal(t, "o4-codex", a.Model)
	assert.Equal(t, 2, a.TotalTurns)
	// Turn 1: in=50000-30000=20000, cached=30000, write=5000, out=1000
	// Turn 2: in=68000-60000=8000, cached=60000, write=0, out=1500
	assert.Equal(t, 28000, a.InputTokens)
	assert.Equal(t, 2500, a.OutputTokens)
	assert.Equal(t, 90000, a.CacheReadTokens)
	assert.Equal(t, 5000, a.CacheWriteTokens)
	assert.Equal(t, 68000, a.CurrentContextTokens)
	assert.Equal(t, 68000, a.PeakContextTokens)
	assert.Equal(t, 272000, a.ReportedContextWindow)
	assert.Equal(t, 2*time.Minute, a.Duration)

	toolMap := make(map[string]int, len(a.ToolCalls))
	for _, tc := range a.ToolCalls {
		toolMap[tc.Name] = tc.Count
	}
	assert.Equal(t, map[string]int{
		"exec_command": 2,
		"apply_patch":  1,
		"shell":        1,
	}, toolMap)

	w := a.ContextWindow()
	assert.Equal(t, 272000, w.Tokens)
	assert.Equal(t, ctxinspect.WindowHarnessReported, w.Source)

	u := a.ContextUsage()
	assert.True(t, u.Known)
	assert.False(t, u.Inferred)
	assert.InDelta(t, 25.0, u.Percent, 0.01)
}

func TestGeminiToSessionAnalytics(t *testing.T) {
	t.Setenv(ctxtext.WindowEnvVar, "")

	var nilGemini *GeminiSessionAnalytics
	assert.Nil(t, nilGemini.ToSessionAnalytics())

	start := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	end := start.Add(15 * time.Minute)

	g15 := &GeminiSessionAnalytics{
		InputTokens:          400_000,
		OutputTokens:         20_000,
		CachedTokens:         300_000,
		ThoughtsTokens:       15_000,
		ToolTokens:           5_000,
		ReportedTotalTokens:  440_000,
		CurrentContextTokens: 200_000,
		TotalTurns:           6,
		Duration:             15 * time.Minute,
		StartTime:            start,
		LastActive:           end,
		Model:                "gemini-1.5-pro",
	}
	s15 := g15.ToSessionAnalytics()
	require.NotNil(t, s15)

	assert.Equal(t, 400_000, s15.InputTokens)
	assert.Equal(t, 20_000, s15.OutputTokens)
	assert.Equal(t, 300_000, s15.CacheReadTokens)
	assert.Equal(t, 15_000, s15.ThoughtsTokens)
	assert.Equal(t, 5_000, s15.ToolTokens)
	assert.Equal(t, 440_000, s15.ReportedTotalTokens)
	assert.True(t, s15.CacheIncludedInInput)
	assert.Equal(t, 440_000, s15.TotalTokens())
	assert.Equal(t, 200_000, s15.CurrentContextTokens)
	assert.Equal(t, 200_000, s15.PeakContextTokens)
	assert.Equal(t, 6, s15.TotalTurns)
	assert.Equal(t, 15*time.Minute, s15.Duration)
	assert.Equal(t, start, s15.StartTime)
	assert.Equal(t, end, s15.LastActive)
	assert.Equal(t, "gemini-1.5-pro", s15.Model)
	assert.InDelta(t, g15.CalculateCost("gemini-1.5-pro"), s15.EstimatedCost, 1e-9)

	w15 := s15.ContextWindow()
	assert.Equal(t, 2_000_000, w15.Tokens)
	assert.Equal(t, ctxinspect.WindowModelDefault, w15.Source)
	assert.InDelta(t, 10.0, s15.ContextUsage().Percent, 0.01)

	// Without ReportedTotalTokens, TotalTokens falls back to Input + Output + Thoughts + Tool (excluding Cached).
	g25 := &GeminiSessionAnalytics{
		InputTokens:          250_000,
		OutputTokens:         10_000,
		CachedTokens:         200_000,
		ThoughtsTokens:       5_000,
		ToolTokens:           2_000,
		CurrentContextTokens: 250_000,
		Model:                "gemini-2.5-pro",
	}
	s25 := g25.ToSessionAnalytics()
	require.NotNil(t, s25)
	assert.Equal(t, 267_000, s25.TotalTokens())

	w25 := s25.ContextWindow()
	assert.Equal(t, 1_000_000, w25.Tokens)
	assert.Equal(t, ctxinspect.WindowModelDefault, w25.Source)
	assert.InDelta(t, 25.0, s25.ContextUsage().Percent, 0.01)

	// New Antigravity Gemini 4 and gemini-pro prefixes resolve to 1M.
	assert.Equal(t, 1_000_000, GeminiContextWindowForModel("gemini-4-neon"))
	assert.Equal(t, 1_000_000, GeminiContextWindowForModel("gemini-4-hydrogen"))
	assert.Equal(t, 1_000_000, GeminiContextWindowForModel("gemini-pro-orchestrator-neon"))
}
