package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func conductorTestProbe(metas []session.ConductorMeta) conductorProbe {
	return conductorProbe{
		list:            func(string) ([]session.ConductorMeta, error) { return metas, nil },
		globalInterval:  func() int { return 15 },
		daemonStale:     func(name string) bool { return name == "ops" },
		bridgeRunning:   func() bool { return true },
		notifierRunning: func() bool { return false },
	}
}

func TestBuildConductorStatus(t *testing.T) {
	menu := &MenuSnapshot{Items: []MenuItem{
		{Type: "session", Session: &MenuSession{ID: "c1", Title: "conductor-ops", Status: session.StatusRunning}},
		{Type: "session", Session: &MenuSession{ID: "w1", Title: "fix login", GroupPath: "web", Status: session.StatusWaiting, Substate: "interactive-menu"}},
		{Type: "session", Session: &MenuSession{ID: "r1", Title: "build", Status: session.StatusRunning}},
		{Type: "group", Group: &MenuGroup{Path: "web"}},
	}}
	metas := []session.ConductorMeta{
		{Name: "ops", HeartbeatEnabled: true, HeartbeatInterval: 5, HeartbeatIdleMinutes: 30},
		{Name: "home", Description: "house"},
	}

	got := buildConductorStatus(menu, metas, 15, func(name string) bool { return name == "ops" })

	if len(got.Conductors) != 2 {
		t.Fatalf("conductors = %d, want 2", len(got.Conductors))
	}
	ops := got.Conductors[0]
	if ops.SessionID != "c1" || ops.Status != "running" || ops.Agent != "claude" {
		t.Errorf("ops = %+v, want session c1 running with the claude agent", ops)
	}
	if ops.Heartbeat != (ConductorHeartbeat{Enabled: true, IntervalMinutes: 5, IdleMinutes: 30, DaemonStale: true}) {
		t.Errorf("ops heartbeat = %+v", ops.Heartbeat)
	}
	home := got.Conductors[1]
	if home.Status != "absent" || home.SessionID != "" || home.Heartbeat.IntervalMinutes != 15 || home.Heartbeat.DaemonStale {
		t.Errorf("home = %+v, want absent with the global interval", home)
	}
	if len(got.NeedsMe) != 1 || got.NeedsMe[0].ID != "w1" || got.NeedsMe[0].Reason != "asks a question" || got.NeedsMe[0].Group != "web" {
		t.Errorf("needsMe = %+v, want only w1 asking a question", got.NeedsMe)
	}
}

func TestBuildConductorStatus_SkipsArchivedAndNilMenu(t *testing.T) {
	empty := buildConductorStatus(nil, nil, 0, func(string) bool { return false })
	if empty.Conductors == nil || empty.NeedsMe == nil {
		t.Fatalf("nil menu must still give empty lists, got %+v", empty)
	}
	menu := &MenuSnapshot{Items: []MenuItem{{Type: "session", Session: &MenuSession{
		ID: "a1", Title: "old", Status: session.StatusWaiting, ArchivedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}}}}
	if got := buildConductorStatus(menu, nil, 0, func(string) bool { return false }); len(got.NeedsMe) != 0 {
		t.Errorf("an archived session is not waiting on anyone: %+v", got.NeedsMe)
	}
}

func TestLoadConductorStatus_ReportsDaemons(t *testing.T) {
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0", Profile: "work"})
	srv.menuData = &fakeMenuDataLoader{snapshot: &MenuSnapshot{}}
	srv.hookStatusLoader = func() map[string]*session.HookStatus { return nil }

	got, err := srv.loadConductorStatus(conductorTestProbe([]session.ConductorMeta{{Name: "ops"}}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile != "work" || !got.BridgeRunning || got.NotifierRunning || len(got.Conductors) != 1 {
		t.Errorf("status = %+v", got)
	}
}

func TestHandleConductorStatus_Guards(t *testing.T) {
	srv := &Server{cfg: Config{Token: "secret"}}
	for _, tc := range []struct {
		method string
		want   int
	}{{http.MethodPost, http.StatusMethodNotAllowed}, {http.MethodGet, http.StatusUnauthorized}} {
		w := httptest.NewRecorder()
		srv.handleConductorStatus(w, httptest.NewRequest(tc.method, "/api/conductor/status", nil))
		if w.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.method, w.Code, tc.want)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: body is not JSON: %v", tc.method, err)
		}
	}
}
