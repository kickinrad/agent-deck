package web

import (
	"net/http"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/needsme"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

// GET /api/conductor/status is the web view of `agent-deck conductor status`
// plus the profile's needs-me list: every conductor configured for the
// server's profile with its live session state and heartbeat settings, the
// bridge and transition-notifier daemons, and the sessions waiting on the
// owner. Session state comes from the menu snapshot (with the hook overlay),
// so it matches the session list and the command center.

// ConductorStatusResponse is the /api/conductor/status body.
type ConductorStatusResponse struct {
	Profile         string             `json:"profile"`
	GeneratedAt     string             `json:"generatedAt"`
	BridgeRunning   bool               `json:"bridgeRunning"`
	NotifierRunning bool               `json:"notifierRunning"`
	Conductors      []ConductorStatus  `json:"conductors"`
	NeedsMe         []ConductorNeedsMe `json:"needsMe"`
}

// ConductorStatus is one configured conductor.
type ConductorStatus struct {
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	Description string `json:"description,omitempty"`
	// SessionID and Title name the conductor's session; both are empty and
	// Status is "absent" when the conductor has no session.
	SessionID string             `json:"sessionId,omitempty"`
	Title     string             `json:"title,omitempty"`
	Status    string             `json:"status"`
	Substate  string             `json:"substate,omitempty"`
	Heartbeat ConductorHeartbeat `json:"heartbeat"`
}

// ConductorHeartbeat is a conductor's heartbeat configuration.
type ConductorHeartbeat struct {
	Enabled bool `json:"enabled"`
	// IntervalMinutes is the conductor's own interval, else the global one;
	// 0 means the heartbeat timer is off.
	IntervalMinutes int `json:"intervalMinutes"`
	// IdleMinutes pauses heartbeats after this much inactivity; 0 = never.
	IdleMinutes int `json:"idleMinutes"`
	// DaemonStale: the installed timer runs a heartbeat script other than
	// this conductor's (re-run conductor setup to fix).
	DaemonStale bool `json:"daemonStale,omitempty"`
}

// ConductorNeedsMe is one session waiting on the owner, with the same reason
// line `agent-deck needs-me` prints.
type ConductorNeedsMe struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Group         string `json:"group,omitempty"`
	Substate      string `json:"substate,omitempty"`
	Reason        string `json:"reason"`
	ConductorName string `json:"conductorName,omitempty"`
}

// conductorProbe reads the host state the endpoint reports. Each field is
// swapped in tests so no test reaches launchctl, systemctl or real config.
type conductorProbe struct {
	list            func(profile string) ([]session.ConductorMeta, error)
	globalInterval  func() int
	daemonStale     func(name string) bool
	bridgeRunning   func() bool
	notifierRunning func() bool
}

var hostConductorProbe = conductorProbe{
	list: session.ListConductorsForProfile,
	globalInterval: func() int {
		settings := session.GetConductorSettings()
		return settings.GetHeartbeatInterval()
	},
	daemonStale:     session.HeartbeatDaemonStale,
	bridgeRunning:   session.IsBridgeDaemonRunning,
	notifierRunning: session.IsTransitionNotifierDaemonRunning,
}

func init() {
	registerFeatureRoutes(func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("/api/conductor/status", s.handleConductorStatus)
	})
}

func (s *Server) handleConductorStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	resp, err := s.loadConductorStatus(hostConductorProbe)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, ErrCodeInternalError, "failed to load conductor status")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) loadConductorStatus(probe conductorProbe) (*ConductorStatusResponse, error) {
	profile := session.GetEffectiveProfile(s.cfg.Profile)
	metas, err := probe.list(profile)
	if err != nil {
		return nil, err
	}
	menu, err := s.menuData.LoadMenuSnapshot()
	if err != nil {
		return nil, err
	}
	refreshSnapshotHookStatuses(menu, s.hookStatusLoader)

	resp := buildConductorStatus(menu, metas, probe.globalInterval(), probe.daemonStale)
	resp.Profile = profile
	resp.BridgeRunning = probe.bridgeRunning()
	resp.NotifierRunning = probe.notifierRunning()
	return resp, nil
}

// buildConductorStatus joins the configured conductors with their sessions in
// the menu and collects the waiting sessions. menu may be nil.
func buildConductorStatus(menu *MenuSnapshot, metas []session.ConductorMeta, globalInterval int, daemonStale func(string) bool) *ConductorStatusResponse {
	resp := &ConductorStatusResponse{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Conductors:  make([]ConductorStatus, 0, len(metas)),
		NeedsMe:     []ConductorNeedsMe{},
	}

	byConductor := map[string]*MenuSession{}
	if menu != nil {
		for _, item := range menu.Items {
			ms := item.Session
			if item.Type != "session" || ms == nil || !ms.ArchivedAt.IsZero() {
				continue
			}
			name := menuConductorName(ms)
			if name != "" && byConductor[name] == nil {
				byConductor[name] = ms
			}
			if ms.Status == session.StatusWaiting {
				resp.NeedsMe = append(resp.NeedsMe, ConductorNeedsMe{
					ID:            ms.ID,
					Title:         ms.Title,
					Group:         ms.GroupPath,
					Substate:      ms.Substate,
					Reason:        needsme.Reason(ms.Substate, ms.SubstateDetail),
					ConductorName: name,
				})
			}
		}
	}

	for i := range metas {
		meta := &metas[i]
		cs := ConductorStatus{
			Name:        meta.Name,
			Agent:       meta.GetAgent(),
			Description: meta.Description,
			Status:      "absent",
			Heartbeat: ConductorHeartbeat{
				Enabled:         meta.HeartbeatEnabled,
				IntervalMinutes: globalInterval,
				IdleMinutes:     meta.GetHeartbeatIdleMinutes(),
			},
		}
		if meta.HeartbeatInterval > 0 {
			cs.Heartbeat.IntervalMinutes = meta.HeartbeatInterval
		}
		if meta.HeartbeatEnabled {
			cs.Heartbeat.DaemonStale = daemonStale(meta.Name)
		}
		if ms := byConductor[meta.Name]; ms != nil {
			cs.SessionID = ms.ID
			cs.Title = ms.Title
			cs.Status = string(ms.Status)
			cs.Substate = ms.Substate
		}
		resp.Conductors = append(resp.Conductors, cs)
	}
	return resp
}

// menuConductorName is a menu session's conductor identity: the stored
// conductor name, else the name in a (possibly decorated) conductor-<name>
// title, else "" for an ordinary session.
func menuConductorName(ms *MenuSession) string {
	if ms.ConductorName != "" {
		return ms.ConductorName
	}
	return session.ConductorNameFromTitle(ms.Title)
}
