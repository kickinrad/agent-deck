package costs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/recall/reader"
)

// An agy step log: each PLANNER_RESPONSE step carries its own usage; the
// last line is cut mid-write.
const antigravityStepLog = `{"step_index":0,"type":"USER_INPUT","content":"hi"}
{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T06:11:38Z","model":"gemini-4-neon-high","input_tokens":1200,"cache_read_tokens":800,"output_tokens":300}
{"step_index":2,"type":"GENERIC","content":"ok"}
not json
{"step_index":3,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T06:11:42Z","model":"gemini-4-neon","input_tokens":50,"cache_read_tokens":0,"output_tokens":10}
{"step_index":5,"type":"PLANNER_RESPONSE","model":"gemini-4-ne`

// A Codex rollout: the model comes from session_meta, then from each
// turn_context; a token_count with an unchanged total (a rate-limit
// refresh) and one with null info are not model calls.
const codexRollout = `{"timestamp":"2026-12-16T17:28:46Z","type":"session_meta","payload":{"id":"sess-1","model":"gpt-5.6-terra"}}
{"timestamp":"2026-12-16T17:29:00Z","type":"event_msg","payload":{"type":"token_count","info":null}}
{"timestamp":"2026-12-16T17:30:44Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100}}}}
{"timestamp":"2026-12-16T17:30:45Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":100}}}}
{"timestamp":"2026-12-16T17:31:00Z","type":"turn_context","payload":{"turn_id":"t2","model":"gpt-6-sol"}}
{"timestamp":"2026-12-16T17:32:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":1400,"output_tokens":150},"last_token_usage":{"input_tokens":2000,"cached_input_tokens":1000,"output_tokens":50}}}}
`

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func agyTranscriptPath(root, conversation string) string {
	return filepath.Join(root, "brain", conversation, ".system_generated", "logs", "transcript.jsonl")
}

func TestScanAntigravityUsage(t *testing.T) {
	path := agyTranscriptPath(t.TempDir(), "conv-1")
	writeFile(t, path, antigravityStepLog)

	got, err := costs.ScanAntigravityUsage(path)
	require.NoError(t, err)
	assert.Equal(t, []reader.Usage{
		{UUID: "agy:conv-1:step:1", TS: time.Date(2026, 12, 16, 6, 11, 38, 0, time.UTC), Model: "gemini-4-neon", In: 1200, Out: 300, CacheR: 800},
		{UUID: "agy:conv-1:step:3", TS: time.Date(2026, 12, 16, 6, 11, 42, 0, time.UTC), Model: "gemini-4-neon", In: 50, Out: 10},
	}, got)
}

func TestScanCodexUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions", "2026", "12", "16", "rollout-2026-12-16T17-28-46-sess-1.jsonl")
	writeFile(t, path, codexRollout)

	got, err := costs.ScanCodexUsage(path)
	require.NoError(t, err)
	assert.Equal(t, []reader.Usage{
		{UUID: "codex:sess-1:ord:1", TS: time.Date(2026, 12, 16, 17, 30, 44, 0, time.UTC), Model: "gpt-5.6-terra", In: 600, Out: 100, CacheR: 400},
		{UUID: "codex:sess-1:ord:2", TS: time.Date(2026, 12, 16, 17, 32, 0, 0, time.UTC), Model: "gpt-6-sol", In: 1000, Out: 50, CacheR: 1000},
	}, got)
}

func TestSyncFromTranscripts_AntigravityAndCodexDedupe(t *testing.T) {
	store := testStore(t)
	pricer := costs.NewPricer(costs.PricerConfig{})
	dir := t.TempDir()
	agy := agyTranscriptPath(dir, "conv-1")
	writeFile(t, agy, antigravityStepLog)
	codex := filepath.Join(dir, "rollout-sess-1.jsonl")
	writeFile(t, codex, codexRollout)
	sessions := []costs.SyncSession{
		{InstanceID: "deck-agy", Tool: costs.ToolAntigravity, TranscriptPath: agy},
		{InstanceID: "deck-codex", Tool: costs.ToolCodex, TranscriptPath: codex},
		{InstanceID: "deck-other", Tool: "gemini", TranscriptPath: codex},
	}

	res := costs.SyncFromTranscripts(store, pricer, sessions)
	require.Empty(t, res.Errors)
	assert.Equal(t, costs.SyncResult{SessionsScanned: 2, EventsImported: 4}, res)

	var ids []string
	rows, err := store.DB().Query("SELECT id FROM cost_events WHERE cost_microdollars > 0 ORDER BY id")
	require.NoError(t, err)
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Close())
	assert.Equal(t, []string{
		"deck-agy_agy:conv-1:step:1", "deck-agy_agy:conv-1:step:3",
		"deck-codex_codex:sess-1:ord:1", "deck-codex_codex:sess-1:ord:2",
	}, ids)

	res = costs.SyncFromTranscripts(store, pricer, sessions)
	assert.Equal(t, costs.SyncResult{SessionsScanned: 2, EventsSkipped: 4}, res)
}

func TestLiveUsageSync_ImportsOnlyWhenTheTranscriptGrows(t *testing.T) {
	store := testStore(t)
	live := costs.NewLiveUsageSync(store, costs.NewPricer(costs.PricerConfig{}))
	path := agyTranscriptPath(t.TempDir(), "conv-1")
	writeFile(t, path, antigravityStepLog)

	n, err := live.Sync("deck-agy", costs.ToolAntigravity, path)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	// Unchanged size: nothing to import.
	n, err = live.Sync("deck-agy", costs.ToolAntigravity, path)
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	// The cut-off step finishes and a new one lands: only it is new.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("on\",\"input_tokens\":1,\"output_tokens\":1}\n{\"step_index\":7,\"type\":\"PLANNER_RESPONSE\",\"model\":\"gemini-4-neon\",\"input_tokens\":5,\"output_tokens\":5}\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	n, err = live.Sync("deck-agy", costs.ToolAntigravity, path)
	require.NoError(t, err)
	assert.Equal(t, 2, n) // step 5 (now complete) and step 7
	sum, err := store.TotalBySession("deck-agy")
	require.NoError(t, err)
	assert.Equal(t, 4, sum.EventCount)
}

func TestStore_RepriceZeroCost(t *testing.T) {
	store := testStore(t)
	pricer := costs.NewPricer(costs.PricerConfig{})
	now := time.Now()
	for _, ev := range []costs.CostEvent{
		{ID: "zero-known", Model: "claude-fable-5", InputTokens: 1_000_000, OutputTokens: 1_000_000},
		{ID: "zero-unknown", Model: "no-such-model", InputTokens: 1000},
		{ID: "zero-no-tokens", Model: "claude-fable-5"},
		{ID: "priced", Model: "claude-fable-5", InputTokens: 1_000_000, CostMicrodollars: 1},
	} {
		ev.SessionID, ev.Timestamp = "deck-1", now
		require.NoError(t, store.WriteCostEvent(ev))
	}

	updated, err := store.RepriceZeroCost(context.Background(), pricer)
	require.NoError(t, err)
	assert.Equal(t, 1, updated)

	costOf := func(id string) int64 {
		var c int64
		require.NoError(t, store.DB().QueryRow("SELECT cost_microdollars FROM cost_events WHERE id = ?", id).Scan(&c))
		return c
	}
	assert.Equal(t, int64(60_000_000), costOf("zero-known")) // $10 in + $50 out
	assert.Equal(t, int64(0), costOf("zero-unknown"))
	assert.Equal(t, int64(1), costOf("priced"))

	updated, err = store.RepriceZeroCost(context.Background(), pricer)
	require.NoError(t, err)
	assert.Equal(t, 0, updated)
}
