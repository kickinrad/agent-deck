package costs_test

import (
	"math"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
)

func TestCacheHitRate(t *testing.T) {
	tests := []struct {
		name       string
		input      int64
		cacheRead  int64
		cacheWrite int64
		want       float64
	}{
		{name: "all zero", input: 0, cacheRead: 0, cacheWrite: 0, want: 0},
		{name: "zero cache read", input: 1000, cacheRead: 0, cacheWrite: 500, want: 0},
		{name: "negative cache read", input: 1000, cacheRead: -10, cacheWrite: 0, want: 0},
		{name: "non-positive denominator", input: -500, cacheRead: 100, cacheWrite: 0, want: 0},
		{name: "all cache read", input: 0, cacheRead: 1000, cacheWrite: 0, want: 1.0},
		{name: "mixed tokens", input: 200, cacheRead: 600, cacheWrite: 200, want: 0.6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := costs.CacheHitRate(tt.input, tt.cacheRead, tt.cacheWrite)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("CacheHitRate(%d, %d, %d) = %v, want %v", tt.input, tt.cacheRead, tt.cacheWrite, got, tt.want)
			}
			m := costs.SessionMetrics{
				InputTokens:      tt.input,
				OutputTokens:     300,
				CacheReadTokens:  tt.cacheRead,
				CacheWriteTokens: tt.cacheWrite,
			}
			if math.Abs(m.CacheHitRate()-tt.want) > 1e-9 {
				t.Errorf("SessionMetrics.CacheHitRate() = %v, want %v", m.CacheHitRate(), tt.want)
			}
			wantTotal := tt.input + 300 + tt.cacheRead + tt.cacheWrite
			if m.TotalTokens() != wantTotal {
				t.Errorf("SessionMetrics.TotalTokens() = %d, want %d", m.TotalTokens(), wantTotal)
			}
		})
	}
}

func TestStore_BatchSessionMetrics_SingleQueryAndCacheHitRate(t *testing.T) {
	s := testStore(t)

	empty, err := s.BatchSessionMetrics([]string{"", "   "})
	if err != nil {
		t.Fatalf("BatchSessionMetrics(empty): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("BatchSessionMetrics(empty) len = %d, want 0", len(empty))
	}

	t1 := time.Date(2025, 11, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2025, 11, 10, 11, 30, 0, 0, time.UTC)

	events := []costs.CostEvent{
		{
			ID: "e1", SessionID: "s1", Timestamp: t1, Model: "claude-sonnet-4-6",
			InputTokens: 100, OutputTokens: 50, CacheReadTokens: 300, CacheWriteTokens: 100,
			CostMicrodollars: 10000,
		},
		{
			ID: "e2", SessionID: "s1", Timestamp: t2, Model: "claude-sonnet-4-6",
			InputTokens: 100, OutputTokens: 70, CacheReadTokens: 300, CacheWriteTokens: 100,
			CostMicrodollars: 15000,
		},
		{
			ID: "e3", SessionID: "s2", Timestamp: t1, Model: "gemini-2.5-pro",
			InputTokens: 500, OutputTokens: 200, CacheReadTokens: 0, CacheWriteTokens: 0,
			CostMicrodollars: 5000,
		},
		{
			ID: "e-other", SessionID: "s-other", Timestamp: t1, Model: "gemini-2.5-pro",
			InputTokens: 999, OutputTokens: 999, CostMicrodollars: 99999,
		},
	}
	for _, ev := range events {
		if err := s.WriteCostEvent(ev); err != nil {
			t.Fatalf("WriteCostEvent(%s): %v", ev.ID, err)
		}
	}

	// Insert one event with SQLite's default datetime format to verify fallback parsing.
	if _, err := s.DB().Exec(`
		INSERT INTO cost_events (id, session_id, timestamp, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_microdollars)
		VALUES ('e4', 's3', '2025-11-10 12:00:00', 'claude-sonnet-4-6', 100, 50, 100, 0, 4000)`); err != nil {
		t.Fatalf("insert sqlite-format event: %v", err)
	}

	got, err := s.BatchSessionMetrics([]string{" s1 ", "s1", "s2", "s3", "missing", ""})
	if err != nil {
		t.Fatalf("BatchSessionMetrics: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if _, ok := got["missing"]; ok {
		t.Errorf("expected session with no events to be omitted")
	}
	if _, ok := got["s-other"]; ok {
		t.Errorf("expected unrequested session s-other to be omitted")
	}

	m1 := got["s1"]
	if m1.SessionID != "s1" || m1.CostMicrodollars != 25000 || m1.EventCount != 2 {
		t.Errorf("s1 summary = %+v, want cost=25000 count=2", m1)
	}
	if m1.InputTokens != 200 || m1.OutputTokens != 120 || m1.CacheReadTokens != 600 || m1.CacheWriteTokens != 200 {
		t.Errorf("s1 tokens = in:%d out:%d cr:%d cw:%d, want 200/120/600/200",
			m1.InputTokens, m1.OutputTokens, m1.CacheReadTokens, m1.CacheWriteTokens)
	}
	if m1.TotalTokens() != 1120 {
		t.Errorf("s1 TotalTokens = %d, want 1120", m1.TotalTokens())
	}
	if math.Abs(m1.CacheHitRate()-0.6) > 1e-9 {
		t.Errorf("s1 CacheHitRate = %v, want 0.6", m1.CacheHitRate())
	}
	if !m1.FirstEventAt.Equal(t1) || !m1.LastEventAt.Equal(t2) {
		t.Errorf("s1 span = [%v, %v], want [%v, %v]", m1.FirstEventAt, m1.LastEventAt, t1, t2)
	}

	m2 := got["s2"]
	if m2.CostMicrodollars != 5000 || m2.CacheHitRate() != 0 {
		t.Errorf("s2 = %+v, want cost=5000 hitRate=0", m2)
	}

	m3 := got["s3"]
	wantT3 := time.Date(2025, 11, 10, 12, 0, 0, 0, time.UTC)
	if !m3.FirstEventAt.Equal(wantT3) || !m3.LastEventAt.Equal(wantT3) {
		t.Errorf("s3 span = [%v, %v], want %v", m3.FirstEventAt, m3.LastEventAt, wantT3)
	}
}

func TestStore_SessionMetrics_IncludesModelsAndSpan(t *testing.T) {
	s := testStore(t)

	t1 := time.Date(2025, 11, 10, 9, 0, 0, 0, time.UTC)
	t2 := time.Date(2025, 11, 10, 14, 15, 0, 0, time.UTC)

	if err := s.WriteCostEvent(costs.CostEvent{
		ID: "e1", SessionID: "sess-a", Timestamp: t1, Model: "claude-sonnet-4-6",
		InputTokens: 400, OutputTokens: 100, CacheReadTokens: 600, CacheWriteTokens: 0,
		CostMicrodollars: 12000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteCostEvent(costs.CostEvent{
		ID: "e2", SessionID: "sess-a", Timestamp: t2, Model: "claude-opus-4-6",
		InputTokens: 200, OutputTokens: 300, CacheReadTokens: 0, CacheWriteTokens: 0,
		CostMicrodollars: 38000,
	}); err != nil {
		t.Fatal(err)
	}

	m, err := s.SessionMetrics("sess-a")
	if err != nil {
		t.Fatalf("SessionMetrics: %v", err)
	}
	if m.SessionID != "sess-a" {
		t.Errorf("SessionID = %q, want sess-a", m.SessionID)
	}
	if m.CostMicrodollars != 50000 || m.EventCount != 2 {
		t.Errorf("cost=%d count=%d, want 50000/2", m.CostMicrodollars, m.EventCount)
	}
	if !m.FirstEventAt.Equal(t1) || !m.LastEventAt.Equal(t2) {
		t.Errorf("span = [%v, %v], want [%v, %v]", m.FirstEventAt, m.LastEventAt, t1, t2)
	}
	if m.Models["claude-sonnet-4-6"] != 12000 || m.Models["claude-opus-4-6"] != 38000 {
		t.Errorf("Models = %v, want sonnet=12000 opus=38000", m.Models)
	}

	empty, err := s.SessionMetrics("no-events")
	if err != nil {
		t.Fatalf("SessionMetrics(no-events): %v", err)
	}
	if empty.SessionID != "no-events" || empty.EventCount != 0 || empty.CostMicrodollars != 0 {
		t.Errorf("empty = %+v, want zero metrics with SessionID set", empty)
	}
	if len(empty.Models) != 0 {
		t.Errorf("empty.Models = %v, want empty", empty.Models)
	}
}

func TestStore_SessionSubtreeRollup_CycleSafe(t *testing.T) {
	s := testStore(t)
	now := time.Now().UTC()

	insertInstance := func(id, parentID string) {
		t.Helper()
		if _, err := s.DB().Exec(
			`INSERT INTO instances (id, title, project_path, created_at, parent_session_id) VALUES (?, ?, '/tmp', ?, ?)`,
			id, id, now.Unix(), parentID,
		); err != nil {
			t.Fatalf("insert instance %s: %v", id, err)
		}
	}

	// Tree: root -> child -> grandchild, plus unrelated.
	insertInstance("root", "")
	insertInstance("child", "root")
	insertInstance("grandchild", "child")
	insertInstance("unrelated", "")

	// Cycle: cyc-a -> cyc-b -> cyc-a.
	insertInstance("cyc-a", "cyc-b")
	insertInstance("cyc-b", "cyc-a")

	events := []costs.CostEvent{
		{ID: "e-root", SessionID: "root", Timestamp: now, Model: "m", CostMicrodollars: 1000},
		{ID: "e-child", SessionID: "child", Timestamp: now, Model: "m", CostMicrodollars: 2500},
		{ID: "e-grand", SessionID: "grandchild", Timestamp: now, Model: "m", CostMicrodollars: 3500},
		{ID: "e-unrel", SessionID: "unrelated", Timestamp: now, Model: "m", CostMicrodollars: 9000},
		{ID: "e-ca", SessionID: "cyc-a", Timestamp: now, Model: "m", CostMicrodollars: 4000},
		{ID: "e-cb", SessionID: "cyc-b", Timestamp: now, Model: "m", CostMicrodollars: 6000},
	}
	for _, ev := range events {
		if err := s.WriteCostEvent(ev); err != nil {
			t.Fatalf("WriteCostEvent(%s): %v", ev.ID, err)
		}
	}

	cost, count, err := s.SessionSubtreeRollup("root")
	if err != nil {
		t.Fatalf("SessionSubtreeRollup(root): %v", err)
	}
	if cost != 6000 || count != 2 {
		t.Errorf("root rollup = (%d, %d), want (6000, 2)", cost, count)
	}

	leafCost, leafCount, err := s.SessionSubtreeRollup("grandchild")
	if err != nil {
		t.Fatalf("SessionSubtreeRollup(grandchild): %v", err)
	}
	if leafCost != 0 || leafCount != 0 {
		t.Errorf("leaf rollup = (%d, %d), want (0, 0)", leafCost, leafCount)
	}

	cycCost, cycCount, err := s.SessionSubtreeRollup("cyc-a")
	if err != nil {
		t.Fatalf("SessionSubtreeRollup(cyc-a): %v", err)
	}
	if cycCost != 6000 || cycCount != 1 {
		t.Errorf("cycle rollup = (%d, %d), want (6000, 1)", cycCost, cycCount)
	}
}
