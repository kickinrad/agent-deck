package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// The stored stop reaches every list Deck reads, from a snapshot that was
// published before the session stopped, and wakes the menu stream.
func TestStoredStopReachesMenuAndSessions(t *testing.T) {
	menu := &fakeMenuDataLoader{snapshot: &MenuSnapshot{Items: []MenuItem{
		{Type: MenuItemTypeSession, Session: &MenuSession{ID: "s1", Title: "one", ReportTargetID: "p1"}},
	}}}
	srv := NewServer(Config{ListenAddr: "127.0.0.1:0"})
	srv.menuData, srv.annotationLoader = menu, nil
	srv.hookStatusLoader = func() map[string]*session.HookStatus { return nil }
	var stop *session.Stop
	srv.stopLoader = func(string) *session.Stop { return stop }

	srv.overlaySnapshot(menu.snapshot)
	before := menuSnapshotFingerprint(menu.snapshot)
	stop = &session.Stop{Reason: session.StopAsking, Text: "Halfway.", At: time.Unix(1, 0).UTC(),
		Asks: []session.Ask{{Kind: session.AskQuestion, Text: "Which room?", Options: []string{"Porch", "Hall"}}}}
	srv.overlaySnapshot(menu.snapshot)
	if menuSnapshotFingerprint(menu.snapshot) == before {
		t.Error("a new stop must change the menu stream's fingerprint")
	}

	type sess struct {
		ReportTargetID string `json:"reportTargetId"`
		Stop           *session.Stop
	}
	get := func(path string, into any) {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rr.Code, rr.Body)
		}
		if err := json.Unmarshal(rr.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path string, s sess) {
		t.Helper()
		if s.ReportTargetID != "p1" || s.Stop == nil || s.Stop.Reason != session.StopAsking || len(s.Stop.Asks) != 1 || len(s.Stop.Asks[0].Options) != 2 {
			t.Errorf("%s: %+v", path, s)
		}
	}
	var list struct{ Sessions []sess }
	get("/api/sessions", &list)
	check("/api/sessions", list.Sessions[0])
	var tree struct{ Items []struct{ Session sess } }
	get("/api/menu", &tree)
	check("/api/menu", tree.Items[0].Session)
	var one struct{ Session sess }
	get("/api/session/s1", &one)
	check("/api/session/s1", one.Session)

	stop = nil
	srv.overlaySnapshot(menu.snapshot)
	if menu.snapshot.Items[0].Session.Stop != nil {
		t.Error("a session that works again must lose its stop")
	}
}
