package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
	"github.com/asheshgoplani/agent-deck/internal/statedb"
)

// newTestCostStore creates an in-memory cost store backed by a temp-dir SQLite database.
func newTestCostStore(t *testing.T) *costs.Store {
	t.Helper()
	dir := t.TempDir()
	sdb, err := statedb.Open(filepath.Join(dir, "costs_test.db"))
	if err != nil {
		t.Fatalf("statedb.Open: %v", err)
	}
	if err := sdb.Migrate(); err != nil {
		t.Fatalf("sdb.Migrate: %v", err)
	}
	t.Cleanup(func() { sdb.Close() })
	return costs.NewStore(sdb.DB())
}

func TestCostsBatch(t *testing.T) {
	store := newTestCostStore(t)

	// Record $0.05 for sess1 (50000 microdollars)
	if err := store.WriteCostEvent(costs.CostEvent{
		ID:               "evt-1",
		SessionID:        "sess1",
		Timestamp:        time.Now(),
		Model:            "claude-sonnet-4-6",
		CostMicrodollars: 50000,
	}); err != nil {
		t.Fatalf("WriteCostEvent sess1: %v", err)
	}

	// Record $1.20 for sess2 (1200000 microdollars)
	if err := store.WriteCostEvent(costs.CostEvent{
		ID:               "evt-2",
		SessionID:        "sess2",
		Timestamp:        time.Now(),
		Model:            "claude-sonnet-4-6",
		CostMicrodollars: 1200000,
	}); err != nil {
		t.Fatalf("WriteCostEvent sess2: %v", err)
	}

	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.SetCostStore(store)

	req := newLocalRequest(http.MethodGet, "/api/costs/batch?ids=sess1,sess2", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Costs map[string]float64 `json:"costs"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Costs == nil {
		t.Fatal("expected non-nil costs map")
	}
	if got := resp.Costs["sess1"]; got < 0.049 || got > 0.051 {
		t.Errorf("sess1 cost = %f, want ~0.05", got)
	}
	if got := resp.Costs["sess2"]; got < 1.19 || got > 1.21 {
		t.Errorf("sess2 cost = %f, want ~1.20", got)
	}
}

func TestCostsBatchNoCostStore(t *testing.T) {
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	// Intentionally do NOT call SetCostStore — costStore remains nil

	req := newLocalRequest(http.MethodGet, "/api/costs/batch?ids=sess1", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with nil costStore, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Costs map[string]float64 `json:"costs"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Costs == nil {
		t.Fatal("expected non-nil empty costs map")
	}
	if len(resp.Costs) != 0 {
		t.Errorf("expected empty costs map, got %v", resp.Costs)
	}
}

func TestCostsBatchUnauthorized(t *testing.T) {
	srv := NewServer(Config{
		ListenAddr: "127.0.0.1:0",
		Token:      "secret-token",
	})

	req := newLocalRequest(http.MethodGet, "/api/costs/batch?ids=sess1", nil)
	// No Authorization header
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("expected UNAUTHORIZED in body, got: %s", rr.Body.String())
	}
}

func TestCostsBatchEmptyIDs(t *testing.T) {
	store := newTestCostStore(t)
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.SetCostStore(store)

	req := newLocalRequest(http.MethodGet, "/api/costs/batch?ids=", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Costs map[string]float64 `json:"costs"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Costs) != 0 {
		t.Errorf("expected empty costs for empty ids, got %v", resp.Costs)
	}
}

func TestCostsBatchMethodNotAllowed(t *testing.T) {
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})

	// PERF-I: POST is now allowed (JSON body form). PUT / DELETE / PATCH
	// remain disallowed so the 405 path still has coverage.
	req := newLocalRequest(http.MethodPut, "/api/costs/batch", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for PUT, got %d: %s", rr.Code, rr.Body.String())
	}
}

// TestCostsBatchPOSTJSONBody exercises the PERF-I POST form with a JSON
// body — mirrors TestCostsBatch but uses the new transport. Guards the
// 414 URI Too Long regression that would come back if the frontend fell
// back to GET + query string for long session lists.
func TestCostsBatchPOSTJSONBody(t *testing.T) {
	store := newTestCostStore(t)
	if err := store.WriteCostEvent(costs.CostEvent{
		ID:               "evt-post-1",
		SessionID:        "sessA",
		Timestamp:        time.Now(),
		Model:            "claude-sonnet-4-6",
		CostMicrodollars: 75000,
	}); err != nil {
		t.Fatalf("WriteCostEvent sessA: %v", err)
	}

	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.SetCostStore(store)

	body := strings.NewReader(`{"ids":["sessA","sessB"]}`)
	req := newLocalRequest(http.MethodPost, "/api/costs/batch", body)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Costs map[string]float64 `json:"costs"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got := resp.Costs["sessA"]; got < 0.074 || got > 0.076 {
		t.Errorf("sessA cost = %f, want ~0.075", got)
	}
}

func TestCostsBatchPOSTInvalidBody(t *testing.T) {
	store := newTestCostStore(t)
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.SetCostStore(store)

	req := newLocalRequest(http.MethodPost, "/api/costs/batch", strings.NewReader("not-json"))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid json, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestHandleCostsBatch_IncludesMetrics(t *testing.T) {
	store := newTestCostStore(t)
	now := time.Now().UTC()

	if err := store.WriteCostEvent(costs.CostEvent{
		ID:               "evt-m-1",
		SessionID:        "sess-a",
		Timestamp:        now.Add(-5 * time.Minute),
		Model:            "claude-sonnet-4-6",
		InputTokens:      1000,
		OutputTokens:     500,
		CacheReadTokens:  3000,
		CacheWriteTokens: 1000,
		CostMicrodollars: 250000,
	}); err != nil {
		t.Fatalf("WriteCostEvent sess-a #1: %v", err)
	}
	if err := store.WriteCostEvent(costs.CostEvent{
		ID:               "evt-m-2",
		SessionID:        "sess-a",
		Timestamp:        now,
		Model:            "claude-sonnet-4-6",
		InputTokens:      500,
		OutputTokens:     250,
		CacheReadTokens:  1500,
		CacheWriteTokens: 500,
		CostMicrodollars: 150000,
	}); err != nil {
		t.Fatalf("WriteCostEvent sess-a #2: %v", err)
	}

	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.SetCostStore(store)

	req := newLocalRequest(http.MethodPost, "/api/costs/batch", strings.NewReader(`{"ids":["sess-a","sess-empty"]}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Costs   map[string]float64            `json:"costs"`
		Metrics map[string]batchSessionMetric `json:"metrics"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got := resp.Costs["sess-a"]; got < 0.399 || got > 0.401 {
		t.Errorf("costs[sess-a] = %f, want 0.40", got)
	}
	m, ok := resp.Metrics["sess-a"]
	if !ok {
		t.Fatalf("expected metrics[sess-a] to be present, got %+v", resp.Metrics)
	}
	if m.CostUSD < 0.399 || m.CostUSD > 0.401 {
		t.Errorf("metrics[sess-a].cost_usd = %f, want 0.40", m.CostUSD)
	}
	// Total tokens = (1000+500+3000+1000) + (500+250+1500+500) = 8250
	if m.Tokens != 8250 {
		t.Errorf("metrics[sess-a].tokens = %d, want 8250", m.Tokens)
	}
	// Cache hit rate = 4500 / (1500 + 4500 + 1500) = 4500 / 7500 = 0.60
	if m.CacheHitRate < 0.599 || m.CacheHitRate > 0.601 {
		t.Errorf("metrics[sess-a].cache_hit_rate = %f, want 0.60", m.CacheHitRate)
	}
	if m.Events != 2 {
		t.Errorf("metrics[sess-a].events = %d, want 2", m.Events)
	}
}

func TestHandleCostsSessionDetail_ExtendedFields(t *testing.T) {
	store := newTestCostStore(t)
	t1 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 17, 10, 42, 0, 0, time.UTC)

	// Insert parent and child instance rows for subtree rollup.
	if _, err := store.DB().Exec(`
		INSERT INTO instances (id, title, project_path, created_at, parent_session_id)
		VALUES ('parent-1', 'Parent', '/tmp', 1, ''),
		       ('child-1', 'Child', '/tmp', 2, 'parent-1')`); err != nil {
		t.Fatalf("insert instances: %v", err)
	}

	events := []costs.CostEvent{
		{
			ID:               "evt-d-1",
			SessionID:        "parent-1",
			Timestamp:        t1,
			Model:            "claude-sonnet-4-6",
			InputTokens:      1000,
			OutputTokens:     400,
			CacheReadTokens:  4000,
			CacheWriteTokens: 0,
			CostMicrodollars: 1000000,
		},
		{
			ID:               "evt-d-2",
			SessionID:        "parent-1",
			Timestamp:        t2,
			Model:            "claude-haiku-4-5",
			InputTokens:      1000,
			OutputTokens:     200,
			CacheReadTokens:  2000,
			CacheWriteTokens: 0,
			CostMicrodollars: 250000,
		},
		{
			ID:               "evt-d-child",
			SessionID:        "child-1",
			Timestamp:        t2,
			Model:            "claude-sonnet-4-6",
			InputTokens:      500,
			OutputTokens:     100,
			CostMicrodollars: 640000,
		},
	}
	for _, ev := range events {
		if err := store.WriteCostEvent(ev); err != nil {
			t.Fatalf("WriteCostEvent %s: %v", ev.ID, err)
		}
	}

	t.Run("without recall activity", func(t *testing.T) {
		srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
		srv.SetCostStore(store)
		srv.sessionActivityLoader = func(string) *sessionActivity { return nil }

		req := newLocalRequest(http.MethodGet, "/api/costs/session?id=parent-1", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}

		var raw map[string]any
		if err := json.NewDecoder(rr.Body).Decode(&raw); err != nil {
			t.Fatalf("decode response: %v", err)
		}

		if _, exists := raw["activity"]; exists {
			t.Errorf("expected activity to be omitted when loader returns nil, got %v", raw["activity"])
		}
		// Cache hit rate = (4000+2000) / (2000+6000+0) = 6000/8000 = 0.75
		if rate, _ := raw["cache_hit_rate"].(float64); rate < 0.749 || rate > 0.751 {
			t.Errorf("cache_hit_rate = %v, want 0.75", raw["cache_hit_rate"])
		}
		if got, _ := raw["first_event_at"].(string); got != t1.Format(time.RFC3339) {
			t.Errorf("first_event_at = %q, want %q", got, t1.Format(time.RFC3339))
		}
		if got, _ := raw["last_event_at"].(string); got != t2.Format(time.RFC3339) {
			t.Errorf("last_event_at = %q, want %q", got, t2.Format(time.RFC3339))
		}
		if got, _ := raw["children_cost_usd"].(float64); got < 0.639 || got > 0.641 {
			t.Errorf("children_cost_usd = %v, want 0.64", raw["children_cost_usd"])
		}
		if got, _ := raw["children_count"].(float64); int(got) != 1 {
			t.Errorf("children_count = %v, want 1", raw["children_count"])
		}
	})

	t.Run("with injected recall activity", func(t *testing.T) {
		srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
		srv.SetCostStore(store)
		srv.sessionActivityLoader = func(id string) *sessionActivity {
			if id != "parent-1" {
				return nil
			}
			return &sessionActivity{
				Turns:      14,
				ToolCalls:  39,
				Errors:     1,
				Interrupts: 0,
				Compacts:   1,
			}
		}

		req := newLocalRequest(http.MethodGet, "/api/costs/session?id=parent-1", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}

		var resp struct {
			Activity *sessionActivity `json:"activity"`
		}
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.Activity == nil {
			t.Fatal("expected activity to be present")
		}
		if resp.Activity.Turns != 14 || resp.Activity.ToolCalls != 39 || resp.Activity.Errors != 1 || resp.Activity.Compacts != 1 {
			t.Errorf("unexpected activity: %+v", resp.Activity)
		}
	})
}
