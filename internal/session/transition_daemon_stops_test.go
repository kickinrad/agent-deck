package session

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// stopRun drives the daemon's stop, record and wake steps over a recorded
// child of one CLI.
type stopRun struct {
	*turnTestFixture
	rec      *stopFixture
	statuses map[string]string
	hooks    map[string]*HookStatus
	wakes    []string
}

func newStopRun(t *testing.T, tool string) *stopRun {
	t.Helper()
	r := &stopRun{turnTestFixture: newTurnTestFixture(t), hooks: map[string]*HookStatus{}}
	r.child.Tool, r.child.ClaudeSessionID = tool, ""
	r.rec = recordStops(t, r.child)
	r.statuses = map[string]string{r.parent.ID: "waiting", r.child.ID: "running"}
	r.d.notifier.wake.send = func(_ *Instance, _, line string) error { r.wakes = append(r.wakes, line); return nil }
	return r
}

func (r *stopRun) pass(t *testing.T, status string) {
	t.Helper()
	r.statuses[r.child.ID] = status
	instances := []*Instance{r.parent, r.child}
	now := time.Now()
	r.d.observeCodexRuns("default", r.byID, r.statuses, now)
	r.d.updateStops("default", instances, r.statuses, r.hooks, now)
	r.d.recordTerminalTurns("default", r.byID, r.statuses, r.hooks)
	r.d.tellAsks("default", r.byID, now)
	r.d.retryOwedWakes("default", r.byID, r.statuses)
}

// restart forgets everything a new daemon process would.
func (r *stopRun) restart() {
	r.d.stops, r.d.lastTurn, r.d.codexTurns, r.d.journaledRun = nil, nil, nil, nil
}

func (r *stopRun) want(t *testing.T, when string, n int, reason StopReason, words string) TransitionNotificationEvent {
	t.Helper()
	got := r.inboxRecords(t)
	if len(got) != n || len(r.wakes) != n {
		t.Fatalf("%s: %d records and %d wakes, want %d of each\n%+v", when, len(got), len(r.wakes), n, got)
	}
	if n == 0 {
		return TransitionNotificationEvent{}
	}
	rec, wake := got[n-1], r.wakes[n-1]
	if rec.Reason != reason || !strings.Contains(rec.Text, words) {
		t.Fatalf("%s: record says %q with %q, want %q with %q", when, rec.Reason, rec.Text, reason, words)
	}
	if first, _, _ := strings.Cut(words, "\n"); !strings.Contains(wake, first) || (reason != StopDone && !strings.Contains(wake, string(reason))) {
		t.Fatalf("%s: wake line %q lacks the reason or the words", when, wake)
	}
	return rec
}

var stopTools = []string{"claude", "codex", "antigravity", "pi"}

func TestStops_EachReachesTheParentOnce(t *testing.T) {
	for _, tool := range stopTools {
		for _, c := range []struct {
			name   string
			status string
			reason StopReason
			words  string
		}{
			{"silent", "waiting", StopSilent, "One coat is on."},
			{"done", "waiting", StopDone, "The shed is painted."},
			{"failed", "waiting", StopFailed, "The brush broke."},
			{"silent", "error", StopFailed, "One coat is on."},
		} {
			t.Run(tool+"/"+c.name+"/"+c.status, func(t *testing.T) {
				r := newStopRun(t, tool)
				r.rec.write(t, recordedStop(t, tool+"-blocked.jsonl"))
				r.pass(t, "running")
				r.want(t, "while it works", 0, "", "")
				r.rec.write(t, recordedStop(t, tool+"-"+c.name+".jsonl"))
				r.pass(t, c.status)
				got := r.inboxRecords(t)
				if len(got) != 1 || len(r.wakes) != 1 || got[0].Reason != c.reason || !strings.Contains(got[0].Text, c.words) {
					t.Fatalf("records %+v\nwakes %q", got, r.wakes)
				}
				if stop := LoadStop(r.child.ID); stop == nil || stop.Reason != c.reason || !strings.Contains(stop.Text, c.words) {
					t.Fatalf("stored %+v", stop)
				}
				r.pass(t, c.status)
				r.restart()
				r.pass(t, c.status)
				if got := r.inboxRecords(t); len(got) != 1 || len(r.wakes) != 1 {
					t.Fatalf("sent again: %d records, wakes %q", len(got), r.wakes)
				}
			})
		}
	}
}

// An ask reaches the parent while the child works on. Its stop is a second
// record, with the new words, and the ask is still open in it.
func TestStops_AskInTheMiddleOfATurn(t *testing.T) {
	for _, tool := range stopTools {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			lines := strings.SplitAfter(recordedStop(t, tool+"-asking.jsonl"), "\n")
			ask := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ASK question") })
			r.rec.write(t, strings.Join(lines[:ask], ""))
			r.pass(t, "running")
			r.want(t, "before the ask", 0, "", "")
			r.rec.write(t, strings.Join(lines[:ask+1], ""))
			r.pass(t, "running")
			rec := r.want(t, "at the ask", 1, StopAsking, "")
			if len(rec.Asks) != 1 || rec.Asks[0].Text != "Which paint?" || !strings.Contains(r.wakes[0], "Which paint?") {
				t.Fatalf("asks %+v, wake %q", rec.Asks, r.wakes[0])
			}
			r.pass(t, "running")
			r.restart()
			r.pass(t, "running")
			r.want(t, "seen again", 1, StopAsking, "")
			r.rec.write(t, strings.Join(lines, ""))
			r.pass(t, "running")
			r.pass(t, "waiting")
			rec = r.want(t, "at the stop", 2, StopAsking, "")
			if len(rec.Asks) != 1 || rec.Text != "The door is sanded." {
				t.Fatalf("the stop lost the open ask or its words: %+v", rec)
			}
		})
	}
}

// The ask was the last thing it wrote: the stop has nothing to add.
func TestStops_AskThatEndsTheTurnIsSentOnce(t *testing.T) {
	for _, tool := range stopTools {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			lines := strings.SplitAfter(recordedStop(t, tool+"-asking.jsonl"), "\n")
			ask := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "ASK question") })
			tail := ""
			if tool == "codex" {
				tail = lines[len(lines)-2] // task_complete
			}
			r.rec.write(t, strings.Join(lines[:ask+1], ""))
			r.pass(t, "running")
			r.rec.write(t, strings.Join(lines[:ask+1], "")+tail)
			r.pass(t, "waiting")
			r.want(t, "after the stop", 1, StopAsking, "")
		})
	}
}

func TestStops_BlockedReachesTheParentOnce(t *testing.T) {
	for _, tool := range []string{"claude", "codex", "antigravity"} {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			r.rec.write(t, recordedStop(t, tool+"-blocked.jsonl"))
			r.pass(t, "running")
			r.rec.pane = recordedStop(t, tool+"-blocked.pane")
			r.pass(t, "waiting")
			r.want(t, "at the prompt", 1, StopBlocked, "sand --grit 80 door")
			r.pass(t, "waiting")
			r.restart()
			r.pass(t, "waiting")
			r.want(t, "seen again", 1, StopBlocked, "sand --grit 80 door")
			r.rec.pane = ""
			r.pass(t, "running")
			r.rec.write(t, recordedStop(t, tool+"-silent.jsonl"))
			r.pass(t, "waiting")
			r.want(t, "at its next stop", 2, StopSilent, "One coat is on.")
		})
	}
}

// Seen live: the hook reports the prompt, then a Notification repeats it.
func TestStops_BlockedHookThenNotification(t *testing.T) {
	r := newStopRun(t, "claude")
	r.rec.write(t, recordedStop(t, "claude-blocked.jsonl"))
	r.pass(t, "running")
	r.rec.pane = recordedStop(t, "claude-blocked.pane")
	at := time.Now()
	r.hooks[r.child.ID] = &HookStatus{Status: "waiting", Event: "PermissionRequest", PermissionPrompt: "Bash `sand door`", ReceivedAt: at, UpdatedAt: at}
	r.pass(t, "waiting")
	r.hooks[r.child.ID] = &HookStatus{Status: "waiting", Event: "Notification", PermissionPrompt: "Bash `sand door`", ReceivedAt: at.Add(6 * time.Second), UpdatedAt: at}
	r.pass(t, "waiting")
	r.want(t, "one prompt", 1, StopBlocked, "Bash `sand door`")
	r.hooks[r.child.ID] = &HookStatus{Status: "waiting", Event: "PermissionRequest", PermissionPrompt: "Bash `sand door`", ReceivedAt: at.Add(9 * time.Second), UpdatedAt: at}
	r.pass(t, "waiting")
	r.want(t, "the same command again", 2, StopBlocked, "Bash `sand door`")
}

// Seen live: a Codex child was reported idle, then in error, while it worked.
func TestStops_WorkingCodexIsNotReported(t *testing.T) {
	r := newStopRun(t, "codex")
	r.rec.write(t, recordedStop(t, "codex-blocked.jsonl"))
	for _, status := range []string{"running", "idle", "error", "waiting"} {
		r.pass(t, status)
		r.want(t, "read as "+status, 0, "", "")
	}
	r.rec.write(t, recordedStop(t, "codex-silent.jsonl"))
	r.pass(t, "waiting")
	r.want(t, "when it stops", 1, StopSilent, "One coat is on.")
}

// With no parent the stored stop is the message, and a finished session does
// not need the owner.
func TestStops_OwnerReadsTheStoredStop(t *testing.T) {
	for name, needs := range map[string]bool{"asking": true, "done": false, "silent": false} {
		t.Run(name, func(t *testing.T) {
			r := newStopRun(t, "claude")
			r.child.ParentSessionID = ""
			saveFixtureRegistry(t, r.turnTestFixture)
			r.rec.write(t, recordedStop(t, "claude-"+name+".jsonl"))
			r.pass(t, "waiting")
			if got := LoadStop(r.child.ID).NeedsOwner(r.child.ReportTargetID()); got != needs {
				t.Fatalf("needs the owner = %v, want %v", got, needs)
			}
			if len(r.wakes) != 0 {
				t.Fatalf("woke %q", r.wakes)
			}
		})
	}
}

// An unchanged session costs no read of its transcript or its pane.
func TestStops_ReadOnce(t *testing.T) {
	r := newStopRun(t, "claude")
	r.rec.write(t, recordedStop(t, "claude-silent.jsonl"))
	reads := 0
	stopPane = func(*Instance) (string, bool) { reads++; return "", true }
	for range 5 {
		r.pass(t, "waiting")
	}
	r.restart()
	r.pass(t, "waiting")
	if reads != 2 { // the parent and the child, once each
		t.Fatalf("%d reads, want 2", reads)
	}
}

// The stored words are cut; the done line at their end is not lost with them.
func TestStops_LongDoneReplyIsOneFinishedRecord(t *testing.T) {
	for _, tool := range []string{"codex", "antigravity"} {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			long := strings.Repeat("One more coat of paint. ", maxStoredStopText/10)
			r.rec.write(t, strings.Replace(recordedStop(t, tool+"-done.jsonl"), "The shed is painted.", long, 1))
			r.pass(t, "waiting")
			hook := &HookStatus{Status: "waiting", Event: "Stop", UpdatedAt: time.Now(), DoneStatus: "ok", DoneSummary: "shed painted"}
			r.d.emitDoneSignals("default", r.byID, map[string]*HookStatus{r.child.ID: hook})
			r.restart()
			r.pass(t, "waiting")
			got := r.inboxRecords(t)
			if len(got) != 1 || got[0].Kind != transitionKindFinished || got[0].DoneSummary != "shed painted" || got[0].Reason != StopDone {
				t.Fatalf("want one finished record, got %+v", got)
			}
		})
	}
}

// A status probe that hangs holds its session's lock. The pass goes on
// without that session, and reads it when it is free.
func TestStops_HeldLockDoesNotStallThePass(t *testing.T) {
	r := newStopRun(t, "claude")
	r.rec.write(t, recordedStop(t, "claude-silent.jsonl"))
	r.child.mu.Lock()
	done := make(chan struct{})
	go func() { r.pass(t, "waiting"); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		r.child.mu.Unlock()
		t.Fatal("the pass waited for the session's lock")
	}
	r.child.mu.Unlock()
	r.pass(t, "waiting")
	r.want(t, "when it is free", 1, StopSilent, "One coat is on.")
}

// Seen live: a child that had no turn yet was reported silent, with no words.
func TestStops_NoTurnYetIsNotReported(t *testing.T) {
	for _, tool := range []string{"codex", "antigravity"} {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			id, agyID := r.child.CodexSessionID, r.child.AntigravitySessionID
			r.child.CodexSessionID, r.child.AntigravitySessionID = "", ""
			for _, status := range []string{"running", "idle", "idle"} {
				r.pass(t, status)
			}
			r.d.emitTurn("default", r.child, r.byID, "running", "idle", time.Now(), true)
			r.want(t, "at its first prompt", 0, "", "")
			r.child.CodexSessionID, r.child.AntigravitySessionID = id, agyID
			full := recordedStop(t, tool+"-silent.jsonl")
			if tool == "codex" { // its log exists before its first turn does
				head := strings.SplitAfterN(full, "\n", 3)
				r.rec.write(t, head[0]+head[1])
				r.pass(t, "idle")
				r.want(t, "with an empty log", 0, "", "")
			}
			r.rec.write(t, full)
			r.pass(t, "running")
			r.pass(t, "idle")
			r.want(t, "after its first turn", 1, StopSilent, "One coat is on.")
		})
	}
}

// Seen live: a child with an older ask open never told its parent it was done.
func TestStops_DoneWithAnOpenAsk(t *testing.T) {
	for _, tool := range stopTools {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			r.rec.write(t, recordedStop(t, tool+"-done-asking.jsonl"))
			r.pass(t, "waiting")
			r.pass(t, "waiting")
			got := r.inboxRecords(t)
			if len(got) != 1 || got[0].Reason != StopDone || got[0].Kind != transitionKindFinished || len(got[0].Asks) != 1 || !strings.Contains(r.wakes[0], "done (ok)") {
				t.Fatalf("records %+v\nwakes %q", got, r.wakes)
			}
			if text := FormatInboxRecords(got, "x"); !strings.Contains(text, "open: ASK question: Which paint?") {
				t.Fatalf("the open ask is not listed:\n%s", text)
			}
		})
	}
}

func TestStops_RefusedPromptIsReportedOnce(t *testing.T) {
	r := newStopRun(t, "claude")
	r.rec.write(t, recordedStop(t, "claude-refused.jsonl"))
	turnSub := turnCachedSubstate
	t.Cleanup(func() { turnCachedSubstate = turnSub })
	turnCachedSubstate = func(*Instance) Substate { return SubstateIdleAtEmptyPrompt }
	r.pass(t, "waiting")
	r.want(t, "after the refusal", 1, StopSilent, "A prompt was refused: Bash `sand --grit 80 door`\n\nI sand the door first.")
	r.rec.write(t, recordedStop(t, "claude-refused.jsonl")+"{\"type\":\"cost-state\"}\n")
	r.pass(t, "waiting")
	r.want(t, "after more bookkeeping lines", 1, StopSilent, "A prompt was refused")
}

// A turn that ended is reported even when neither its conversation nor its
// log can be found.
func TestStops_TurnWithNoLogIsStillReported(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name    string
		started time.Time
		sign    func(t *testing.T, r *stopRun)
	}{
		{"it started long ago", old, func(*testing.T, *stopRun) {}},
		{"its hook says so", time.Now(), func(_ *testing.T, r *stopRun) {
			r.hooks[r.child.ID] = &HookStatus{Status: "waiting", Event: "Stop", UpdatedAt: time.Now()}
		}},
		{"its turn count says so", time.Now(), func(t *testing.T, r *stopRun) {
			r.turnSeq(t, 2)
		}},
		{"the comms spool says so", time.Now(), func(t *testing.T, r *stopRun) {
			spoolTurn(t, CommsSpoolEntry{Harness: "antigravity", Event: "Stop", Edge: CommsEdgeTurnEnd, Instance: r.child.ID, Text: "Hello."})
		}},
	} {
		for _, tool := range []string{"codex", "antigravity"} {
			t.Run(tool+"/"+c.name, func(t *testing.T) {
				r := newStopRun(t, tool)
				r.child.CodexSessionID, r.child.AntigravitySessionID = "", ""
				r.child.LastStartedAt = c.started
				r.pass(t, "running")
				c.sign(t, r)
				r.pass(t, "waiting")
				if got := r.inboxRecords(t); len(got) != 1 || len(r.wakes) != 1 {
					t.Fatalf("%d records and %d wakes, want 1 of each", len(got), len(r.wakes))
				}
			})
		}
	}
}

// Nothing says whether a child that just started has had a turn: its report
// waits for the boot timeout and is then sent, not lost.
func TestStops_UnsureStartIsHeldThenReported(t *testing.T) {
	for _, tool := range []string{"codex", "antigravity"} {
		t.Run(tool, func(t *testing.T) {
			r := newStopRun(t, tool)
			r.child.CodexSessionID, r.child.AntigravitySessionID = "", ""
			r.child.LastStartedAt = time.Now()
			r.pass(t, "running")
			r.pass(t, "waiting")
			r.pass(t, "waiting")
			r.want(t, "just started", 0, "", "")
			r.child.LastStartedAt = time.Now().Add(-2 * restartBootTimeout())
			r.pass(t, "waiting")
			r.pass(t, "waiting")
			if got := r.inboxRecords(t); len(got) != 1 {
				t.Fatalf("after the boot timeout: %d records, want 1", len(got))
			}
		})
	}
}

// The live sequence: blocked, then "No" at the prompt.
func TestStops_BlockedThenRefusedLive(t *testing.T) {
	r := newStopRun(t, "claude")
	turnSub := turnCachedSubstate
	t.Cleanup(func() { turnCachedSubstate = turnSub })
	turnCachedSubstate = func(*Instance) Substate { return SubstateIdleAtEmptyPrompt }
	r.rec.write(t, recordedStop(t, "claude-refused-live.jsonl"))
	r.pass(t, "waiting")
	r.pass(t, "idle")
	r.want(t, "after the refusal", 1, StopSilent, "A prompt was refused: Write `/work/shed/plan.txt`")
}

// Seen live: a first report with no words was followed within 90 seconds by a
// reply, a permission prompt and a refusal, and none of them reached the parent.
func TestStops_AnEmptyReportHidesNothingAfterIt(t *testing.T) {
	turnSub := turnCachedSubstate
	t.Cleanup(func() { turnCachedSubstate = turnSub })
	for _, c := range []struct {
		tool, file string
		reason     StopReason
		words      string
	}{
		{"claude", "silent", StopSilent, "One coat is on."},
		{"antigravity", "silent", StopSilent, "One coat is on."},
		{"antigravity", "blocked", StopBlocked, "Requesting permission for:"},
		{"antigravity", "canceled-live", StopSilent, "Interrupted before it finished"},
	} {
		t.Run(c.tool+"/"+c.file, func(t *testing.T) {
			r := newStopRun(t, c.tool)
			event := TransitionNotificationEvent{ChildSessionID: r.child.ID, ChildTitle: r.child.Title, Profile: "default", FromStatus: "running", ToStatus: "waiting", Timestamp: time.Now()}
			if got := r.d.notifier.NotifyTransition(event); got.DeliveryResult != transitionDeliveryCommitted {
				t.Fatalf("the empty report was not sent: %+v", got)
			}
			turnCachedSubstate = func(*Instance) Substate { return SubstateIdleAtEmptyPrompt }
			r.rec.write(t, recordedStop(t, c.tool+"-"+c.file+".jsonl"))
			r.rec.pane = agyRest
			if c.file == "blocked" {
				r.rec.pane = recordedStop(t, "antigravity-blocked.pane")
			}
			r.pass(t, "waiting")
			r.want(t, "after an empty report", 2, c.reason, c.words)
		})
	}
}
