package session

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The notify daemon reads each stop once (ReadStop), stores it, and sends it
// to the session it reports to. A session with no report target answers to
// the owner, who reads the stored result (needs-me, the web payload).

const (
	// maxStoredStopText bounds the words kept for lists and menus.
	maxStoredStopText = 4096
	// stopPathRetry is how long a session with no transcript is left before
	// the next search for one.
	stopPathRetry = 15 * time.Second
)

// seenStop is a session's stop as this daemon last read it.
type seenStop struct {
	storedStop
	settled bool
	status  string
	native  string // the conversation ids path was found with
	path    string // the transcript, "" when there is none
	pathAt  time.Time
	size    int64
}

// updateStops reads the stop of every session of the pass.
func (d *TransitionDaemon) updateStops(profile string, instances []*Instance, statuses map[string]string, hooks map[string]*HookStatus, now time.Time) {
	for _, inst := range instances {
		if instanceBusy(inst) {
			continue
		}
		d.readStopOnce(profile, inst, instances, stopEvidence{status: statuses[inst.ID], hook: hooks[inst.ID], now: now})
	}
	for id := range d.stops[profile] {
		if _, ok := statuses[id]; !ok {
			delete(d.stops[profile], id)
		}
	}
}

// stopForTurn is the stop behind a turn end emitTurn is about to report.
func (d *TransitionDaemon) stopForTurn(profile string, inst *Instance, byID map[string]*Instance, to string, captured *HookStatus) seenStop {
	var hook *HookStatus
	if !strings.EqualFold(strings.TrimSpace(inst.Tool), "pi") { // Pi has no permission hook, and its pass reads the file once
		hook = d.statusSnapshot(inst.ID)
	}
	if hookBlocks(captured) {
		// The file can hold a later event by now (an async SessionStart).
		merged := *captured
		if hook != nil && merged.PermissionPrompt == "" {
			merged.PermissionPrompt = hook.PermissionPrompt
		}
		hook = &merged
	}
	peers := make([]*Instance, 0, len(byID))
	for _, peer := range byID {
		peers = append(peers, peer)
	}
	return d.readStopOnce(profile, inst, peers, stopEvidence{status: to, hook: hook, now: time.Now()})
}

// readStopOnce returns the session's stop, reading it only when its evidence
// changed since the last read, by this daemon or the one before it, and
// stores what it read.
func (d *TransitionDaemon) readStopOnce(profile string, inst *Instance, peers []*Instance, ev stopEvidence) seenStop {
	prev, known := d.stops[profile][inst.ID]
	if !known {
		if stored, ok := loadStoredStop(inst.ID); ok {
			prev = seenStop{storedStop: stored, settled: true}
		}
	}
	next := prev
	next.status = normalizeStatusString(ev.status)
	next.findTranscript(inst, peers, ev.now)
	next.Key, next.size = stopKey(inst, next.path, ev)
	if !prev.settled || next.Key != prev.Key {
		if next.workedOnWithoutAsking(prev) {
			next.Stop, next.settled = Stop{}, true
		} else {
			next.Stop, next.settled = readStop(inst, peers, ev)
		}
		next.Stop.Text = capTextBytes(next.Stop.Text, maxStoredStopText)
		if samePrompt(prev.Stop, next.Stop, ev.hook) {
			next.Stop.At = prev.Stop.At
		}
		next.Told = slices.DeleteFunc(slices.Clone(prev.Told), func(text string) bool {
			return !slices.ContainsFunc(next.Stop.Asks, func(a Ask) bool { return a.Text == text })
		})
	}
	d.rememberStop(profile, inst.ID, prev, next)
	return next
}

// rememberStop keeps next, and writes it when readers or a later daemon would
// miss something without it.
func (d *TransitionDaemon) rememberStop(profile, id string, prev, next seenStop) {
	changed := !reflect.DeepEqual(prev.Stop, next.Stop) || !slices.Equal(prev.Told, next.Told) || prev.ToldText != next.ToldText
	atRest := isRecordableTurnStatus(next.status) && prev.Key != next.Key
	if (changed || atRest) && (next.settled || next.Stop.Reason == StopAsking) {
		if err := writeStoredStop(id, next.storedStop); err != nil {
			commsLog.Warn("stop_store_failed", slog.String("instance", id), slog.String("error", err.Error()))
		}
	}
	if d.stops == nil {
		d.stops = map[string]map[string]seenStop{}
	}
	if d.stops[profile] == nil {
		d.stops[profile] = map[string]seenStop{}
	}
	d.stops[profile][id] = next
}

// findTranscript keeps the transcript found last time while the session holds
// the same conversation: finding it can walk directories and processes.
func (s *seenStop) findTranscript(inst *Instance, peers []*Instance, now time.Time) {
	if IsAntigravityCompatible(inst.Tool) && inst.effectiveAntigravitySessionID() == "" && now.Sub(s.pathAt) >= antigravityScanMinInterval {
		// Only a status probe binds an agy conversation, and beside a TUI
		// this daemon makes none.
		inst.UpdateAntigravitySession()
		s.pathAt = now
	}
	native := inst.ClaudeSessionID + "|" + inst.CodexSessionID + "|" + inst.AntigravitySessionID + "|" + inst.PiSessionID
	if native == s.native {
		if s.path != "" {
			if _, err := os.Stat(s.path); err == nil {
				return
			}
		} else if now.Sub(s.pathAt) < stopPathRetry {
			return
		}
	}
	s.native, s.path, s.pathAt = native, LiveTranscriptPath(inst, peers), now
}

// workedOnWithoutAsking spares a working session the read: it had nothing
// open, and what it wrote since names no ask.
func (s seenStop) workedOnWithoutAsking(prev seenStop) bool {
	if s.status != string(StatusRunning) || !prev.settled || len(prev.Stop.Asks) > 0 || s.path == "" || s.path != prev.path || s.size < prev.size {
		return false
	}
	f, err := os.Open(s.path) // #nosec G304 -- the session's own transcript
	if err != nil {
		return false
	}
	defer f.Close()
	added, err := io.ReadAll(io.NewSectionReader(f, prev.size, s.size-prev.size))
	return err == nil && !bytes.Contains(added, []byte("ASK")) && !bytes.Contains(added, []byte("NEED:"))
}

// samePrompt reports the prompt that was open already: a later look, or the
// Notification that follows its PermissionRequest, does not make it a new one.
func samePrompt(prev, next Stop, hook *HookStatus) bool {
	if prev.Reason != StopBlocked || next.Reason != StopBlocked || prev.Text != next.Text {
		return false
	}
	asked := hookBlocks(hook) && strings.EqualFold(strings.TrimSpace(hook.Event), "PermissionRequest")
	return !asked || !hookReceivedAt(hook).After(prev.At)
}

// allTold reports that the parent already has these very words and asks: the
// child asked in the middle of its turn, and then stopped with nothing new.
func (s seenStop) allTold() bool {
	return s.Stop.Reason == StopAsking && s.ToldText != "" && s.ToldText == turnTextHash(s.Stop.Text) && len(s.untold()) == 0
}

func (s seenStop) untold() []string {
	var out []string
	for _, ask := range s.Stop.Asks {
		if !slices.Contains(s.Told, ask.Text) {
			out = append(out, ask.Text)
		}
	}
	return out
}

// noteAsksTold records that the parent has the session's open asks.
func (d *TransitionDaemon) noteAsksTold(profile, id string) {
	prev, ok := d.stops[profile][id]
	if !ok || len(prev.Stop.Asks) == 0 {
		return
	}
	next := prev
	next.Told, next.ToldText = nil, turnTextHash(prev.Stop.Text)
	for _, ask := range prev.Stop.Asks {
		next.Told = append(next.Told, ask.Text)
	}
	d.rememberStop(profile, id, prev, next)
}

// tellAsks sends a new ask to the session's parent while the session works
// on, or while background work holds its turn open. A session at rest is
// reported by emitTurn.
func (d *TransitionDaemon) tellAsks(profile string, byID map[string]*Instance, now time.Time) {
	if !GetNotificationsSettings().GetTransitionEventsEnabled() {
		return
	}
	for id, s := range d.stops[profile] {
		inst := byID[id]
		if inst == nil || s.Stop.Reason != StopAsking || (s.settled && isRecordableTurnStatus(s.status)) ||
			inst.ReportTargetID() == "" || !instanceAcceptsTransitionEvents(inst) {
			continue
		}
		untold := s.untold()
		if len(untold) == 0 {
			continue
		}
		event := TransitionNotificationEvent{
			ChildSessionID: id, ChildTitle: inst.Title, Profile: profile, Kind: transitionKindAsk,
			FromStatus: string(StatusRunning), ToStatus: string(StatusRunning), Timestamp: now,
			LastOutputHash: askSignalPrefix + turnTextHash(strings.Join(untold, "\n")) + "@" + strconv.FormatInt(s.size, 10),
			restartJudged:  true,
		}
		d.attachStop(&event, inst, byID, s.Stop)
		if result := d.notifier.NotifyTransition(event); result.DeliveryResult != transitionDeliveryFailed {
			d.journalStop(event, inst, byID)
			d.noteAsksTold(profile, id)
		}
	}
}

// attachStop puts the reason and the words of a stop on its record.
func (d *TransitionDaemon) attachStop(event *TransitionNotificationEvent, inst *Instance, byID map[string]*Instance, stop Stop) {
	event.Reason, event.Asks, event.Tier = stop.Reason, stop.Asks, TurnTierUrgent
	event.Text = CapTurnText(stop.Text, ResolveInboxConfigForInstance(parentInstanceFor(inst, byID)).GetMaxTextBytes())
}

// emitBlocked reports a permission prompt or a menu on the child's screen.
func (d *TransitionDaemon) emitBlocked(profile string, inst *Instance, byID map[string]*Instance, event TransitionNotificationEvent, stop Stop, attention string) (TransitionNotificationEvent, bool) {
	event.LastOutputHash = attention // a quiet boot's own name for it
	if attention == "" {
		event.LastOutputHash = stop.blockedSignal()
	}
	d.attachStop(&event, inst, byID, stop)
	if isSelfSuppressedConductor(inst) && !eventAnswersSend(event) {
		return dropSelfConductorTurn(event, true), true
	}
	result := d.notifier.NotifyTransition(event)
	if result.DeliveryResult == transitionDeliveryFailed {
		return result, false
	}
	if result.DeliveryResult == transitionDeliveryCommitted {
		d.journalStop(event, inst, byID)
		_ = BumpInboxStats(statsParentForIn(inst, byID), func(s *InboxStats) { s.RecordsUrgent++ })
	}
	d.commsStatusEdge(inst, event.FromStatus, event.ToStatus, event.Timestamp)
	return result, true
}

// journalStop journals a stop with no turn behind it, for the remote export.
func (d *TransitionDaemon) journalStop(event TransitionNotificationEvent, inst *Instance, byID map[string]*Instance) {
	entry := TurnJournalEntry{
		TS: event.Timestamp, Child: inst.ID, Profile: event.Profile, Status: event.ToStatus, Tier: event.Tier,
		Trigger: event.Trigger, FromID: event.FromID, Text: event.Text, Reason: event.Reason, Asks: event.Asks,
		Signal: event.LastOutputHash,
	}
	keep := ResolveInboxConfigForInstance(parentInstanceFor(inst, byID)).GetJournalKeep()
	if _, err := AppendTurnJournal(entry, keep); err != nil {
		commsLog.Warn("turn_journal_append_failed", slog.String("child", inst.ID), slog.String("error", err.Error()))
	}
}
