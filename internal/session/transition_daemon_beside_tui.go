package session

import (
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/statedb"
)

// A live TUI owns the status of the sessions it loaded. While its user is
// attached to a session it goes on polling those, but it reads no new ones, so
// a session launched meanwhile keeps the "starting" its launch stored. The
// daemon probes such a session itself, for as long as that TUI lives.

// unpolledAfter is how long a session may stay "starting" before the TUI is
// taken not to know it: longer than the slowest TUI status pass
// (ui.maxStatusInterval, 10 s).
const unpolledAfter = 15 * time.Second

const unpolledMetaKey = "daemon_polled_beside_tui"

// unpolledSessions is what the daemon probes beside a TUI. It is stored, since
// a restarted daemon could not tell it from the status the daemon wrote.
type unpolledSessions struct {
	TUIs []string `json:"tuis"` // the TUIs that do not know the sessions
	IDs  []string `json:"ids"`
}

// unpolledBesideTUI returns the sessions no live TUI polls.
func (d *TransitionDaemon) unpolledBesideTUI(profile string, db *statedb.StateDB, instances []*Instance, statuses map[string]string, now time.Time) []*Instance {
	tuis, err := db.AliveInstances()
	if err != nil {
		return nil
	}
	known, loaded := d.unpolled[profile]
	if !loaded {
		if raw, err := db.GetMeta(unpolledMetaKey); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), &known)
		}
	}
	next := unpolledSessions{TUIs: tuis}
	for _, tui := range tuis {
		if !slices.Contains(known.TUIs, tui) {
			known.IDs = nil // a TUI that started since loaded every session
		}
	}
	var out []*Instance
	for _, inst := range instances {
		if statuses[inst.ID] == string(StatusStopped) || statuses[inst.ID] == string(StatusQueued) {
			continue
		}
		stuck := statuses[inst.ID] == string(StatusStarting) && now.Sub(launchedAt(inst)) > unpolledAfter
		if stuck || slices.Contains(known.IDs, inst.ID) {
			out, next.IDs = append(out, inst), append(next.IDs, inst.ID)
		}
	}
	if !slices.Equal(known.IDs, next.IDs) || !slices.Equal(known.TUIs, next.TUIs) {
		raw, err := json.Marshal(next)
		if err == nil {
			err = db.SetMeta(unpolledMetaKey, string(raw))
		}
		if err != nil {
			sessionLog.Warn("unpolled_sessions_not_stored", slog.String("profile", profile), slog.String("error", err.Error()))
		}
	}
	if d.unpolled == nil {
		d.unpolled = map[string]unpolledSessions{}
	}
	d.unpolled[profile] = next
	return out
}

// launchedAt is when the session's process last started, as far as is stored.
func launchedAt(inst *Instance) time.Time {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	if inst.LastStartedAt.IsZero() {
		return inst.CreatedAt
	}
	return inst.LastStartedAt
}
