package web

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
	"github.com/asheshgoplani/agent-deck/internal/statedb"
	"github.com/asheshgoplani/agent-deck/internal/watcher"
)

// GET /api/watchers/status is the web view of `agent-deck watcher list`: the
// profile's watchers from state.db with their health (from each watcher's
// state.json, the thresholds `watcher list` uses) and their latest events.
// The database is opened read-only per request, so the endpoint never
// migrates or writes it.

// watcherEventLimit caps the events returned per watcher.
const watcherEventLimit = 20

// WatchersStatusResponse is the /api/watchers/status body.
type WatchersStatusResponse struct {
	Profile  string          `json:"profile"`
	Watchers []WatcherStatus `json:"watchers"`
}

// WatcherStatus is one watcher.
type WatcherStatus struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Conductor string `json:"conductor,omitempty"`
	// Health is healthy, warning or error from the watcher's state.json,
	// or unknown when it has none yet.
	Health      string         `json:"health"`
	ErrorCount  int            `json:"errorCount"`
	LastEventAt string         `json:"lastEventAt,omitempty"`
	Events      []WatcherEvent `json:"events"`
}

// WatcherEvent is one routed event, newest first. The body is left out.
type WatcherEvent struct {
	At        string `json:"at"`
	Sender    string `json:"sender"`
	Subject   string `json:"subject"`
	RoutedTo  string `json:"routedTo,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

// watcherStateLoad reads a watcher's state.json; tests swap it.
var watcherStateLoad = watcher.LoadState

func init() {
	registerFeatureRoutes(func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("/api/watchers/status", s.handleWatchersStatus)
	})
}

func (s *Server) handleWatchersStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	profile := session.GetEffectiveProfile(s.cfg.Profile)
	watchers, err := loadWatchersStatus(profile)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, ErrCodeInternalError, "failed to load watchers")
		return
	}
	writeJSON(w, http.StatusOK, WatchersStatusResponse{Profile: profile, Watchers: watchers})
}

// loadWatchersStatus reads the profile's watchers. A profile with no
// state.db yet has no watchers.
func loadWatchersStatus(profile string) ([]WatcherStatus, error) {
	out := []WatcherStatus{}
	path, err := session.GetDBPathForProfile(profile)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	db, err := statedb.OpenReadOnlyLive(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.LoadWatchers()
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		events, err := db.LoadWatcherEvents(row.ID, watcherEventLimit)
		if err != nil {
			return nil, err
		}
		ws := WatcherStatus{
			Name:      row.Name,
			Type:      row.Type,
			Status:    row.Status,
			Conductor: row.Conductor,
			Health:    "unknown",
			Events:    make([]WatcherEvent, 0, len(events)),
		}
		if st, err := watcherStateLoad(row.Name); err == nil && st != nil {
			ws.Health = string(st.Health())
			ws.ErrorCount = st.ErrorCount
			if !st.LastEventTS.IsZero() {
				ws.LastEventAt = st.LastEventTS.UTC().Format(time.RFC3339)
			}
		}
		for _, e := range events {
			ws.Events = append(ws.Events, WatcherEvent{
				At:        e.CreatedAt.UTC().Format(time.RFC3339),
				Sender:    e.Sender,
				Subject:   e.Subject,
				RoutedTo:  e.RoutedTo,
				SessionID: e.SessionID,
			})
		}
		out = append(out, ws)
	}
	return out, nil
}
