package session

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// owedWakeFixture is a daemon with the production wake path, up to the
// `session send` child, whose outcome the test chooses.
type owedWakeFixture struct {
	*turnTestFixture
	outcome  error
	sends    atomic.Int32
	occupied bool // a menu or a draft is on the parent's screen
	looks    int
	probes   int
	statuses map[string]string
}

func newOwedWakeFixture(t *testing.T) *owedWakeFixture {
	t.Helper()
	f := &owedWakeFixture{turnTestFixture: newTurnTestFixture(t)}
	f.statuses = map[string]string{f.parent.ID: "waiting", f.child.ID: "waiting"}
	origExec, origBackoff, origLook := wakeNudgeExec, owedWakeBackoff, owedWakeLook
	t.Cleanup(func() { wakeNudgeExec, owedWakeBackoff, owedWakeLook = origExec, origBackoff, origLook })
	owedWakeBackoff, owedWakeLook = []time.Duration{0}, 0
	wakeNudgeExec = func(context.Context, string, ...string) error {
		f.sends.Add(1)
		return f.outcome
	}
	f.restart()
	return f
}

// restart is a new daemon process over the same files.
func (f *owedWakeFixture) restart() {
	w := defaultWakeNudgeWiring()
	w.nudger = NewWakeNudger(0)
	w.isIdle = func(p *Instance, _ string) bool { f.probes++; return f.statuses[p.ID] != "running" }
	w.look = func(p *Instance) bool { f.looks++; return !f.occupied }
	f.d.notifier.wake = w
}

func (f *owedWakeFixture) stop(t *testing.T, id, text string) {
	t.Helper()
	f.appendTurn(t, fxHuman("u-"+id, "go"), fxAssistantText("a-"+id, text))
	f.d.recordTerminalTurns("default", f.byID, f.statuses, nil)
	f.d.notifier.Flush()
}

func (f *owedWakeFixture) pass() {
	f.d.retryOwedWakes("default", f.byID, f.statuses)
	f.d.notifier.Flush()
}

func (f *owedWakeFixture) wantSends(t *testing.T, want int32, when string) {
	t.Helper()
	if got := f.sends.Load(); got != want {
		t.Fatalf("%s: %d wakes, want %d", when, got, want)
	}
}

// A half-written message or an open menu refuses the wake. It is sent again
// for as long as it takes, and never after it landed.
func TestOwedWake_RefusedIsSentAgain(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.outcome = wakeRefusalErr(WakeRefusedExitCode)
	f.stop(t, "1", "Built.")
	f.wantSends(t, 1, "at the commit")
	for range 8 {
		f.pass()
	}
	f.wantSends(t, 9, "while the box holds a draft")
	f.outcome = nil
	f.pass()
	f.wantSends(t, 10, "once the box is empty")
	f.pass()
	f.restart()
	f.pass()
	f.wantSends(t, 10, "after it landed, and after a restart")
	f.stop(t, "2", "Built more.")
	f.wantSends(t, 11, "for the next stop")
}

func TestOwedWake_BusyParentIsWokenWhenFree(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.statuses[f.parent.ID] = "running"
	f.stop(t, "1", "Built.")
	f.pass()
	f.wantSends(t, 0, "in the parent's turn")
	f.restart()
	f.statuses[f.parent.ID] = "idle"
	f.pass()
	f.pass()
	f.wantSends(t, 1, "when the parent is free")
}

func TestOwedWake_DrainedRecordOwesNothing(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.outcome = wakeRefusalErr(WakeRefusedExitCode)
	f.stop(t, "1", "Built.")
	if _, _, err := DrainForPrompt(f.parent.ID); err != nil {
		t.Fatal(err)
	}
	f.pass()
	f.wantSends(t, 1, "after the parent read the record")
}

// A send that may have typed its line waits. Claude drains its inbox at the
// prompt, so a record that still waits proves the line never went in; Codex
// does not, so it could get the line twice.
func TestOwedWake_UnsureSend(t *testing.T) {
	for tool, again := range map[string]int32{"claude": 2, "codex": 1} {
		t.Run(tool, func(t *testing.T) {
			f := newOwedWakeFixture(t)
			f.parent.Tool = tool
			f.d.storages = map[string]*Storage{}
			f.outcome = errors.New("killed")
			f.commit(t)
			f.pass()
			f.wantSends(t, 1, "right after an unsure send")
			f.restart() // forgets the wait, as a minute would
			f.pass()
			f.wantSends(t, again, "a minute later")
		})
	}
}

// commit puts one record in the parent's inbox and lets the daemon wake it.
func (f *owedWakeFixture) commit(t *testing.T) {
	t.Helper()
	commitTestRecord(t, f.parent.ID, TransitionNotificationEvent{ChildSessionID: f.child.ID, Tier: TurnTierUrgent, Text: "Built.", LastOutputHash: "turn:x"})
	f.pass()
}

func TestOwedWake_RefusalsBackOff(t *testing.T) {
	f := newOwedWakeFixture(t)
	owedWakeBackoff = []time.Duration{time.Hour}
	f.outcome = wakeRefusalErr(WakeRefusedExitCode)
	f.stop(t, "1", "Built.")
	f.pass()
	f.wantSends(t, 1, "inside the backoff")
}

// A menu that waits for its answer costs looks, and no send.
func TestOwedWake_OccupiedPaneIsNotSentTo(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.occupied = true
	f.stop(t, "1", "Built.")
	for range 5 {
		f.pass()
	}
	f.wantSends(t, 0, "while the parent's pane is occupied")
	if f.looks != 6 {
		t.Fatalf("%d looks, want 6", f.looks)
	}
	f.occupied = false
	f.pass()
	f.wantSends(t, 1, "once the pane is free")
}

func TestOwedWake_WaitGrowsToFiveMinutes(t *testing.T) {
	if last := owedWakeBackoff[len(owedWakeBackoff)-1]; last != 5*time.Minute {
		t.Fatalf("the longest wait is %v", last)
	}
	var tries wakeTries
	now := time.Now()
	for range 20 {
		if !tries.begin("p", now) {
			t.Fatal("a refused wake must stay owed")
		}
		tries.failed("p", 0, now)
		if tries.begin("p", now.Add(4*time.Second)) {
			t.Fatal("tried again at once")
		}
		now = now.Add(5 * time.Minute)
	}
}

// The pass has read the parent's status: the wake does not probe it again.
func TestOwedWake_UsesTheStatusOfThePass(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.d.notifier.wake.setPassStatuses(f.statuses, false)
	f.stop(t, "1", "Built.")
	f.wantSends(t, 1, "with the status known")
	if f.probes != 0 {
		t.Fatalf("probed the parent %d times", f.probes)
	}
}

// A Pi that will never take the wake keeps the record and is left alone.
func TestOwedWake_PermanentRefusalStopsTrying(t *testing.T) {
	f := newOwedWakeFixture(t)
	f.occupied = true
	f.stop(t, "1", "Built.")
	f.occupied = false
	w := f.d.notifier.wake
	if !w.tries.begin(f.parent.ID, time.Now()) {
		t.Fatal("the wake is not owed")
	}
	w.wakeEnded(f.parent, pendingFingerprints(f.parent.ID), errWakeRefusedForGood)
	f.pass()
	f.wantSends(t, 0, "after a refusal for good")
	if len(f.inboxRecords(t)) != 1 {
		t.Fatal("the record must stay in the inbox")
	}
}

// A Pi with no wake socket is typed its doorbell. The wake is settled by what
// became of that line, not by its start.
func TestOwedWake_TypedPiDoorbellIsSettledByItsSend(t *testing.T) {
	w := newPiWakeFixture(t, replyWith("submitted"))
	w.parent.PiSocketExported = false
	piWakeSocketFor = func(string, string) string { return filepath.Join(filepath.Dir(w.ext.path), "none.sock") }
	wakeNudgeExec = func(context.Context, string, ...string) error { return wakeRefusalErr(WakeRefusedExitCode) }
	commitTestRecord(t, w.parent.ID, TransitionNotificationEvent{ChildSessionID: w.child.ID, Tier: TurnTierUrgent, Text: "Built.", LastOutputHash: "turn:x"})
	var legs legTracker
	outcome := make(chan error, 1)
	wakeDispatch(&legs, w.parent, "default", "[INBOX] x", func(err error) { outcome <- err })
	if err := <-outcome; !wakeRefusedUntyped(err) {
		t.Fatalf("outcome %v, want the refusal of the send", err)
	}
}

// A parent this pass could not read is left for the next one, unprobed.
func TestOwedWake_ParentThePassCouldNotReadIsNotProbed(t *testing.T) {
	f := newOwedWakeFixture(t)
	w := f.d.notifier.wake
	w.setPassStatuses(map[string]string{f.child.ID: "waiting"}, false)
	f.stop(t, "1", "Built.")
	f.pass()
	f.wantSends(t, 0, "with the parent unread")
	if f.probes != 0 {
		t.Fatalf("probed the parent %d times", f.probes)
	}
	w.setPassStatuses(f.statuses, false)
	f.pass()
	f.wantSends(t, 1, "in the next pass")
}

// With the TUI open the daemon reads no pane itself, so a wake probes its
// parent: one parent per pass.
func TestOwedWake_OneProbePerPassBesideTheTUI(t *testing.T) {
	f := newOwedWakeFixture(t)
	w := f.d.notifier.wake
	other := NewInstanceWithTool("conductor-two", f.parent.ProjectPath, "claude")
	f.byID[other.ID], f.statuses[other.ID] = other, "waiting"
	for _, id := range []string{f.parent.ID, other.ID} {
		commitTestRecord(t, id, TransitionNotificationEvent{ChildSessionID: f.child.ID, Tier: TurnTierUrgent, Text: "Built.", LastOutputHash: "turn:x"})
	}
	for pass := 1; pass <= 2; pass++ {
		w.setPassStatuses(nil, true)
		f.pass()
		if f.probes != pass {
			t.Fatalf("pass %d: %d probes", pass, f.probes)
		}
	}
	f.wantSends(t, 2, "after two passes")
}

// A wake that goes over Claude's own socket enters no input box and no menu.
func TestPaneTakesWake_ClaudeSocketNeedsNoFreePane(t *testing.T) {
	prevPane, prevRides := stopPane, ridesClaudeSocket
	t.Cleanup(func() { stopPane, ridesClaudeSocket = prevPane, prevRides })
	stopPane = func(*Instance) (string, bool) { return recordedStop(t, "claude-blocked.pane"), true }
	parent := &Instance{ID: "p", Title: "conductor-ops", Tool: "claude"}
	for _, socket := range []bool{false, true} {
		ridesClaudeSocket = func(*Instance) bool { return socket }
		if got := paneTakesWake(parent); got != socket {
			t.Fatalf("socket %v: takes the wake = %v", socket, got)
		}
	}
}
