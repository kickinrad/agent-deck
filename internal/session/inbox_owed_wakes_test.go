package session

import (
	"context"
	"errors"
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
	statuses map[string]string
}

func newOwedWakeFixture(t *testing.T) *owedWakeFixture {
	t.Helper()
	f := &owedWakeFixture{turnTestFixture: newTurnTestFixture(t)}
	f.statuses = map[string]string{f.parent.ID: "waiting", f.child.ID: "waiting"}
	origExec, origBackoff := wakeNudgeExec, owedWakeBackoff
	t.Cleanup(func() { wakeNudgeExec, owedWakeBackoff = origExec, origBackoff })
	owedWakeBackoff = []time.Duration{0}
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
	w.isIdle = func(p *Instance, _ string) bool { return f.statuses[p.ID] != "running" }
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
