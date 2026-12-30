package session

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/send"
	"github.com/asheshgoplani/agent-deck/internal/tmux"
)

// An urgent record owes its parent one wake. The wake can miss: the parent is
// in a turn, a half-written message is in its input box, a menu is open, or
// its budget is spent. The debt stays until a wake lands: the notify daemon
// asks again on every pass, and only a wake that landed marks the records it
// was for (<data>/runtime/woken/<parent>.json). A record is never announced
// twice, by this daemon or the one after it.

// owedWakeBackoff paces the tries at a parent whose wakes are refused. The
// last step repeats for as long as the wake is owed.
var owedWakeBackoff = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

// unsureWakeRetry is the shortest wait after a send that may have typed its line.
const unsureWakeRetry = time.Minute

// owedWakeLook is how long a parent whose pane is occupied is left before the
// next look at it. A look sends nothing.
var owedWakeLook = 15 * time.Second

var (
	// errWakeRefused is a wake that reached nothing.
	errWakeRefused = errors.New("wake refused before anything was typed")
	// errWakeRefusedForGood is one that would be refused every time.
	errWakeRefusedForGood = errors.New("wake refused for good")
)

type wakeTry struct {
	inFlight bool
	failures int
	next     time.Time
}

// wakeTries tracks the wakes on their way to each parent.
type wakeTries struct {
	mu sync.Mutex
	by map[string]*wakeTry
}

// begin claims the parent for one wake, false while another is on its way or
// the parent is left alone for a while.
func (t *wakeTries) begin(parentID string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	try := t.by[parentID]
	if try == nil {
		if t.by == nil {
			t.by = map[string]*wakeTry{}
		}
		try = &wakeTry{}
		t.by[parentID] = try
	}
	if try.inFlight || now.Before(try.next) {
		return false
	}
	try.inFlight = true
	return true
}

// due reports that begin would claim the parent now.
func (t *wakeTries) due(parentID string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	try := t.by[parentID]
	return try == nil || (!try.inFlight && !now.Before(try.next))
}

// landed forgets the parent's failures.
func (t *wakeTries) landed(parentID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.by, parentID)
}

// unsent releases a claim nothing was sent for, for the next try after wait.
func (t *wakeTries) unsent(parentID string, wait time.Duration, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if try := t.by[parentID]; try != nil {
		try.inFlight, try.next = false, now.Add(wait)
	}
}

// failed releases a claim whose send failed. The wait grows with each failure.
func (t *wakeTries) failed(parentID string, atLeast time.Duration, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if try := t.by[parentID]; try != nil {
		wait := owedWakeBackoff[min(try.failures, len(owedWakeBackoff)-1)]
		try.inFlight, try.next = false, now.Add(max(wait, atLeast))
		try.failures++
	}
}

// wakeEnded settles one wake after its send ran. fingerprints are the records
// that were waiting when it was sent; the turn it starts reads them all.
func (w *wakeNudgeWiring) wakeEnded(parent *Instance, fingerprints []string, err error) {
	switch {
	case err == nil, errors.Is(err, errWakeRefusedForGood):
		markWoken(parent.ID, fingerprints)
		w.tries.landed(parent.ID)
	case errors.Is(err, errWakeRefused) || wakeRefusedUntyped(err):
		w.tries.failed(parent.ID, 0, time.Now())
	default:
		// The line may have been typed. A parent whose own prompt drains its
		// inbox would hold no such record any more, so one that still does is
		// asked again. Another harness is not: it could get the line twice.
		if wakeNeedsDrainHint(parent) {
			markWoken(parent.ID, fingerprints)
		}
		w.tries.failed(parent.ID, unsureWakeRetry, time.Now())
	}
}

// paneTakesWake looks at the parent's pane once: false while it shows a menu,
// a running turn or a half-written message. A pane that cannot be read is
// left to the guards of the send itself.
func paneTakesWake(parent *Instance) bool {
	raw, ok := stopPane(parent)
	if !ok || ridesPiSocket(parent) {
		return true
	}
	if PaneBusy(parent.Tool, raw) {
		return false
	}
	return !paneOccupied(parent, raw) || ridesClaudeSocket(parent)
}

// paneOccupied reports a menu or a half-written message, which a typed line
// would run into.
func paneOccupied(parent *Instance, raw string) bool {
	if PaneMenuOpen(parent.Tool, raw) {
		return true
	}
	draft := ""
	switch {
	case IsClaudeCompatible(parent.Tool):
		draft, _ = send.ComposerDraft(raw, tmux.StripANSI)
	case IsCodexCompatible(parent.Tool):
		draft, _ = send.CodexComposerDraft(raw, tmux.StripANSI)
	}
	return draft != ""
}

// ridesClaudeSocket reports whether the wake goes over Claude's messaging
// socket (send_transport = "auto"), as `session send` chooses it: it joins
// Claude's own queue and enters no input box and no menu. A seam for tests.
var ridesClaudeSocket = func(parent *Instance) bool {
	cfg, err := LoadUserConfig()
	if err != nil || cfg == nil || cfg.GetSendTransport() != "auto" ||
		!IsClaudeCompatible(parent.Tool) || parent.ClaudeSessionID == "" || parent.IsSSH() {
		return false
	}
	_, err = ClaudeSocketTargetFor(parent)
	return err == nil
}

// wakePass is what the daemon's current pass knows of every session.
type wakePass struct {
	statuses  map[string]string // what it probed itself
	besideTUI bool              // the TUI probes, and its rows can be stale
	probes    atomic.Int32
}

// setPassStatuses gives the wakes of one daemon pass the statuses it probed.
func (w *wakeNudgeWiring) setPassStatuses(probed map[string]string, besideTUI bool) {
	w.pass.Store(&wakePass{statuses: probed, besideTUI: besideTUI})
}

func (w *wakeNudgeWiring) endPass() { w.pass.Store(nil) }

// free reports whether the parent can be woken now. A pass that probes asks
// nothing again, and a parent it could not read waits for the next one. Beside
// the TUI a pass probes one parent, so that hung ones cannot add up.
func (w *wakeNudgeWiring) free(parent *Instance, targetKind string) bool {
	pass := w.pass.Load()
	switch {
	case w.isIdle == nil:
		return false
	case pass == nil:
		return w.isIdle(parent, targetKind)
	case !pass.besideTUI:
		return isWakeTarget(parent, targetKind) && atItsPrompt(pass.statuses[parent.ID])
	}
	return isWakeTarget(parent, targetKind) && pass.probes.Add(1) == 1 && w.isIdle(parent, targetKind)
}

func atItsPrompt(status string) bool {
	st := normalizeStatusString(status)
	return st == string(StatusIdle) || st == string(StatusWaiting)
}

// retryOwedWakes wakes every parent that is free now and holds a record no
// wake has landed for.
func (d *TransitionDaemon) retryOwedWakes(profile string, byID map[string]*Instance, statuses map[string]string) {
	if d.notifier == nil || d.notifier.wake == nil {
		return
	}
	for id, parent := range byID {
		if !atItsPrompt(statuses[id]) || !d.notifier.wake.tries.due(id, time.Now()) {
			continue
		}
		if event, owed := owedWake(parent); owed {
			event.Profile = profile
			if d.notifier.fireWakeNudge(parent, event) {
				_ = BumpInboxStats(id, func(s *InboxStats) { s.WakeupsUrgent++ })
			}
		}
	}
}

// owedWake is the newest record waiting in the parent's inbox that it has not
// been woken for, among those that may wake it.
func owedWake(parent *Instance) (TransitionNotificationEvent, bool) {
	if !InboxHasPending(parent.ID) {
		return TransitionNotificationEvent{}, false
	}
	events, err := ReadInboxEvents(parent.ID)
	if err != nil {
		return TransitionNotificationEvent{}, false
	}
	woken, reads, cfg := loadWoken(parent.ID), loadResultReads(parent.ID), ResolveInboxConfigForInstance(parent)
	for _, ev := range slices.Backward(events) {
		ev = parentWakeEvent(ev, parent)
		fp := recordFingerprint(ev)
		if cfg.WakesFor(ev.Tier) && isWakeTarget(parent, ev.TargetKind) && !slices.Contains(woken, fp) &&
			!reads.covers(ev) && !turnAlreadyConsumed(parent.ID, fp) {
			return ev, true
		}
	}
	return TransitionNotificationEvent{}, false
}

func recordFingerprint(ev TransitionNotificationEvent) string {
	if ev.TurnFingerprint != "" {
		return ev.TurnFingerprint
	}
	return TurnFingerprint(ev)
}

func pendingFingerprints(parentID string) []string {
	events, err := ReadInboxEvents(parentID)
	if err != nil {
		return nil
	}
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = recordFingerprint(ev)
	}
	return out
}

func wokenPath(parentID string) string {
	return filepath.Join(runtimeDirOrTemp("woken"), sanitizeInboxName(parentID)+".json")
}

func loadWoken(parentID string) []string {
	data, err := os.ReadFile(wokenPath(parentID)) // #nosec G304 -- sanitized id under the data dir
	if err != nil {
		return nil
	}
	var out []string
	if err := json.Unmarshal(data, &out); err != nil {
		commsLog.Warn("woken_file_unreadable", slog.String("parent", parentID), slog.String("error", err.Error()))
	}
	return out
}

// markWoken records that a wake landed for these records. It keeps no more
// than what still waits and what it adds.
func markWoken(parentID string, fingerprints []string) {
	if len(fingerprints) == 0 {
		return
	}
	pending := pendingFingerprints(parentID)
	keep := slices.DeleteFunc(loadWoken(parentID), func(fp string) bool {
		return !slices.Contains(pending, fp) || slices.Contains(fingerprints, fp)
	})
	data, err := json.Marshal(append(keep, fingerprints...))
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(wokenPath(parentID)), 0o700); err == nil {
			err = writeFileDurable(wokenPath(parentID), data, 0o600)
		}
	}
	if err != nil {
		commsLog.Warn("woken_store_failed", slog.String("parent", parentID), slog.String("error", err.Error()))
	}
}
