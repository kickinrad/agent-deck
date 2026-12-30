package session

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// An urgent record owes its parent one wake. The wake can miss: the parent is
// in a turn, a half-written message is in its input box, a menu is open, or
// its budget is spent. The debt stays until a wake lands: the notify daemon
// asks again on every pass, and only a wake that landed marks the records it
// was for (<data>/runtime/woken/<parent>.json). A record is never announced
// twice, by this daemon or the one after it.

// owedWakeBackoff paces the tries at a parent that refuses the typed line. The
// last step repeats for as long as the wake is owed.
var owedWakeBackoff = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}

// unsureWakeRetry is the wait after a send that may have typed its line.
const unsureWakeRetry = time.Minute

// errWakeRefused is a wake that reached nothing.
var errWakeRefused = errors.New("wake refused before anything was typed")

type wakeTry struct {
	inFlight bool
	refusals int
	next     time.Time
}

// wakeTries tracks the wakes on their way to each parent.
type wakeTries struct {
	mu sync.Mutex
	by map[string]*wakeTry
}

// begin claims the parent for one wake, false while another is on its way or
// the parent refused one moments ago.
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

func (t *wakeTries) end(parentID string, refused bool, next time.Duration, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	try := t.by[parentID]
	if try == nil {
		return
	}
	try.inFlight = false
	if refused {
		next = owedWakeBackoff[min(try.refusals, len(owedWakeBackoff)-1)]
		try.refusals++
	} else {
		try.refusals = 0
	}
	try.next = now.Add(next)
}

// wakeEnded settles one wake. fingerprints are the records that were waiting
// when it was sent; the turn it starts reads them all.
func (w *wakeNudgeWiring) wakeEnded(parent *Instance, fingerprints []string, err error) {
	switch {
	case err == nil:
		markWoken(parent.ID, fingerprints)
		w.tries.end(parent.ID, false, 0, time.Now())
	case errors.Is(err, errWakeRefused) || wakeRefusedUntyped(err):
		w.tries.end(parent.ID, true, 0, time.Now())
	default:
		// The line may have been typed. A parent whose own prompt drains its
		// inbox would hold no such record any more, so one that still does is
		// asked again. Another harness is not: it could get the line twice.
		if wakeNeedsDrainHint(parent) {
			markWoken(parent.ID, fingerprints)
		}
		w.tries.end(parent.ID, false, unsureWakeRetry, time.Now())
	}
}

// retryOwedWakes wakes every parent that is free now and holds a record no
// wake has landed for.
func (d *TransitionDaemon) retryOwedWakes(profile string, byID map[string]*Instance, statuses map[string]string) {
	if d.notifier == nil || d.notifier.wake == nil {
		return
	}
	for id, parent := range byID {
		if st := normalizeStatusString(statuses[id]); st != string(StatusIdle) && st != string(StatusWaiting) {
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
