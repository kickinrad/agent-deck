package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/asheshgoplani/agent-deck/internal/statedb"
	"github.com/asheshgoplani/agent-deck/internal/watcher"
)

// seedWatcherDB writes one watcher and one routed event into the profile's
// state.db under the test's isolated HOME.
func seedWatcherDB(t *testing.T, profile string) {
	t.Helper()
	path, err := session.GetDBPathForProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := statedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.SaveWatcher(&statedb.WatcherRow{ID: "w-1", Name: "inbox", Type: "gmail", Status: "running", Conductor: "ops", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveWatcherEvent("w-1", "k-1", "ana@example.com", "invoice due", "ops", "sess-9", "secret body", 100); err != nil {
		t.Fatal(err)
	}
}

func TestHandleWatchersStatus(t *testing.T) {
	profile := "watchers-web-test"
	seedWatcherDB(t, profile)
	last := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	orig := watcherStateLoad
	watcherStateLoad = func(name string) (*watcher.WatcherState, error) {
		return &watcher.WatcherState{AdapterHealthy: true, ErrorCount: 4, LastEventTS: last}, nil
	}
	t.Cleanup(func() { watcherStateLoad = orig })

	srv := &Server{cfg: Config{Profile: profile}}
	w := httptest.NewRecorder()
	srv.handleWatchersStatus(w, httptest.NewRequest(http.MethodGet, "/api/watchers/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got WatchersStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Watchers) != 1 {
		t.Fatalf("watchers = %+v, want one", got.Watchers)
	}
	ws := got.Watchers[0]
	if ws.Name != "inbox" || ws.Type != "gmail" || ws.Status != "running" || ws.Conductor != "ops" {
		t.Errorf("watcher = %+v", ws)
	}
	if ws.Health != "warning" || ws.ErrorCount != 4 || ws.LastEventAt != "2026-12-01T09:00:00Z" {
		t.Errorf("health = %q errors = %d last = %q, want warning/4/2026-12-01T09:00:00Z", ws.Health, ws.ErrorCount, ws.LastEventAt)
	}
	if len(ws.Events) != 1 || ws.Events[0].Subject != "invoice due" || ws.Events[0].SessionID != "sess-9" {
		t.Errorf("events = %+v", ws.Events)
	}
	if strings.Contains(w.Body.String(), "secret body") {
		t.Error("the event body must not be sent")
	}
}

func TestHandleWatchersStatus_NoDatabase(t *testing.T) {
	srv := &Server{cfg: Config{Profile: "watchers-web-empty"}}
	w := httptest.NewRecorder()
	srv.handleWatchersStatus(w, httptest.NewRequest(http.MethodGet, "/api/watchers/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got WatchersStatusResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Watchers == nil || len(got.Watchers) != 0 {
		t.Errorf("watchers = %#v, want an empty list", got.Watchers)
	}
}

func TestWatcherStateHealth(t *testing.T) {
	for _, tc := range []struct {
		state watcher.WatcherState
		want  watcher.HealthStatus
	}{
		{watcher.WatcherState{AdapterHealthy: true}, watcher.HealthStatusHealthy},
		{watcher.WatcherState{AdapterHealthy: true, ErrorCount: 3}, watcher.HealthStatusWarning},
		{watcher.WatcherState{AdapterHealthy: true, ErrorCount: 10}, watcher.HealthStatusError},
		{watcher.WatcherState{AdapterHealthy: false}, watcher.HealthStatusError},
	} {
		if got := tc.state.Health(); got != tc.want {
			t.Errorf("%+v: Health() = %q, want %q", tc.state, got, tc.want)
		}
	}
}
