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
				CacheReadTokens:  tt.cacheRead,
				CacheWriteTokens: tt.cacheWrite,
			}
			if math.Abs(m.CacheHitRate()-tt.want) > 1e-9 {
				t.Errorf("SessionMetrics.CacheHitRate() = %v, want %v", m.CacheHitRate(), tt.want)
			}
		})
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

	if m.InputTokens != 600 || m.OutputTokens != 400 || m.CacheReadTokens != 600 || m.CacheWriteTokens != 0 {
		t.Errorf("tokens = %+v, want in 600, out 400, cache read 600, cache write 0", m)
	}

	// SQLite's default datetime format parses too, and other sessions stay out.
	if _, err := s.DB().Exec(`
		INSERT INTO cost_events (id, session_id, timestamp, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_microdollars)
		VALUES ('e3', 'sess-b', '2025-11-10 12:00:00', 'claude-sonnet-4-6', 100, 50, 100, 0, 4000)`); err != nil {
		t.Fatalf("insert sqlite-format event: %v", err)
	}
	b, err := s.SessionMetrics("sess-b")
	if err != nil {
		t.Fatalf("SessionMetrics(sess-b): %v", err)
	}
	if want := time.Date(2025, 11, 10, 12, 0, 0, 0, time.UTC); !b.FirstEventAt.Equal(want) || b.EventCount != 1 {
		t.Errorf("sess-b = %+v, want one event at %v", b, want)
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
