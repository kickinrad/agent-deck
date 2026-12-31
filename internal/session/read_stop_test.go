package session

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const stopNativeID = "11111111-2222-3333-4444-555555555555"

// stopFixture places a recorded session of one CLI (testdata/stops) where
// that CLI writes it, with the pane the CLI drew.
type stopFixture struct {
	inst       *Instance
	transcript string
	pane       string
}

func newStopFixture(t *testing.T, tool, name string) *stopFixture {
	t.Helper()
	reviewTestHome(t, "default")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := recordStops(t, NewInstanceWithTool("shed", project, tool))
	if name != "" {
		f.write(t, recordedStop(t, tool+"-"+name+".jsonl"))
	}
	return f
}

// recordStops binds inst to a recorded conversation of its CLI, on a pane
// the test draws.
func recordStops(t *testing.T, inst *Instance) *stopFixture {
	t.Helper()
	t.Setenv("CODEX_HOME", "")
	stubCodexPaneOpenPaths(t, nil, errors.New("no pane"))
	f := &stopFixture{inst: inst}
	home := os.Getenv("HOME")
	switch inst.Tool {
	case "claude":
		inst.ClaudeSessionID = stopNativeID
		f.transcript = filepath.Join(GetClaudeConfigDir(), "projects", ConvertToClaudeDirName(inst.ProjectPath), stopNativeID+".jsonl")
	case "codex":
		inst.CodexSessionID = stopNativeID
		f.transcript = filepath.Join(CodexHomeDirForInstance(inst), "sessions", "2026", "12", "30", "rollout-2026-12-30T10-00-00-"+stopNativeID+".jsonl")
	case "antigravity":
		inst.AntigravitySessionID = stopNativeID
		f.transcript = filepath.Join(home, ".gemini", "antigravity-cli", "brain", stopNativeID, ".system_generated", "logs", "transcript.jsonl")
	case "pi":
		f.transcript = filepath.Join(home, ".pi", "agent-deck", inst.ID, "s.jsonl")
	}
	if err := os.MkdirAll(filepath.Dir(f.transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	prevPane, prevDead := stopPane, stopPaneDead
	stopPane = func(*Instance) (string, bool) { return f.pane, true }
	stopPaneDead = func(*Instance) bool { return false }
	t.Cleanup(func() { stopPane, stopPaneDead = prevPane, prevDead })
	return f
}

func recordedStop(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "stops", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *stopFixture) write(t *testing.T, body string) {
	t.Helper()
	body = strings.NewReplacer("SID", stopNativeID, "CWD", f.inst.ProjectPath).Replace(body)
	if err := os.WriteFile(f.transcript, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *stopFixture) read(status Status) Stop {
	f.inst.Status = status
	return ReadStop(f.inst, nil)
}

func TestReadStop(t *testing.T) {
	paint := []Ask{{AskQuestion, "Which paint?", []string{"Oil", "Water"}}}
	open := []Ask{{AskTask, "Open the shed", []string{"Done"}}}
	for _, tool := range []string{"claude", "codex", "antigravity", "pi"} {
		for _, c := range []struct {
			name   string
			status Status
			want   Stop
		}{
			{"asking", StatusWaiting, Stop{Reason: StopAsking, Asks: paint, Text: "The door is sanded."}},
			{"working", StatusRunning, Stop{Reason: StopAsking, Asks: open, Text: "On it.\n\nASK task: Open the shed"}},
			{"done", StatusWaiting, Stop{Reason: StopDone, Asks: []Ask{}, Text: "The shed is painted.\n\n===AGENTDECK_DONE=== status=ok summary=shed painted"}},
			{"done-asking", StatusWaiting, Stop{Reason: StopDone, Asks: paint, Text: "The shed is painted.\n\n===AGENTDECK_DONE=== status=ok summary=shed painted"}},
			{"failed", StatusIdle, Stop{Reason: StopFailed, Asks: []Ask{}, Text: "The brush broke.\n\n===AGENTDECK_DONE=== status=fail summary=no brush"}},
			{"silent", StatusIdle, Stop{Reason: StopSilent, Asks: []Ask{}, Text: "One coat is on. Shall I do a second?"}},
			{"silent", StatusError, Stop{Reason: StopFailed, Asks: []Ask{}, Text: "One coat is on. Shall I do a second?"}},
			{"silent", StatusRunning, Stop{}},
			{"blocked", StatusRunning, Stop{}},
			{"silent", StatusStopped, Stop{}},
		} {
			t.Run(tool+"/"+c.name+"/"+string(c.status), func(t *testing.T) {
				got := newStopFixture(t, tool, c.name).read(c.status)
				if (got.Reason != StopNone) == got.At.IsZero() {
					t.Fatalf("at = %v for %q", got.At, got.Reason)
				}
				got.At, got.done = time.Time{}, nil
				if !reflect.DeepEqual(got, c.want) {
					t.Fatalf("got  %+v\nwant %+v", got, c.want)
				}
			})
		}
	}
}

func TestReadStop_Blocked(t *testing.T) {
	for _, c := range []struct{ tool, pane, want string }{
		{"claude", "claude-blocked.pane", "Bash command\nsand --grit 80 door\nSand the shed door\nThis command requires approval\nDo you want to proceed?"},
		{"claude", "claude-menu.pane", "☐ Paint\nWhich paint goes on the door?"},
		{"codex", "codex-blocked.pane", "Would you like to run the following command?\nReason: sand the shed door\n$ sand --grit 80 door"},
		{"antigravity", "antigravity-blocked.pane", "Requesting permission for:\nsand --grit 80 door\nRun this command?"},
	} {
		t.Run(c.pane, func(t *testing.T) {
			f := newStopFixture(t, c.tool, "blocked")
			f.pane = recordedStop(t, c.pane)
			if got := f.read(StatusWaiting); got.Reason != StopBlocked || got.Text != c.want {
				t.Fatalf("got %+v\nwant blocked on %q", got, c.want)
			}
		})
	}
}

func TestReadStop_BlockedByHook(t *testing.T) {
	f := newStopFixture(t, "claude", "blocked")
	now := time.Now()
	hook := &HookStatus{Status: "waiting", Event: "PermissionRequest", PermissionPrompt: "Bash `sand door`", ReceivedAt: now.Add(-time.Second), UpdatedAt: now}
	ev := stopEvidence{status: "waiting", hook: hook, now: now}

	f.pane = "> "
	if stop, settled := readStop(f.inst, nil, ev); stop.Reason == StopBlocked || settled {
		t.Fatalf("before the dialog is drawn: %+v, settled %v", stop, settled)
	}
	f.pane = recordedStop(t, "claude-blocked.pane")
	if stop, settled := readStop(f.inst, nil, ev); stop.Reason != StopBlocked || stop.Text != "Bash `sand door`" || !stop.At.Equal(hook.ReceivedAt) || !settled {
		t.Fatalf("with the dialog: %+v, settled %v", stop, settled)
	}
	f.pane, ev.now = "> ", now.Add(time.Minute)
	if stop, _ := readStop(f.inst, nil, ev); stop.Reason == StopBlocked {
		t.Fatalf("after the dialog closed: %+v", stop)
	}
}

// Seen live: a Codex child was reported idle, then in error, with no words,
// while it was still working.
func TestReadStop_CodexStillWorks(t *testing.T) {
	for _, status := range []Status{StatusIdle, StatusWaiting, StatusError} {
		f := newStopFixture(t, "codex", "blocked")
		f.inst.Status = status
		if got := ReadStop(f.inst, nil); got.Reason != StopNone {
			t.Fatalf("%s while its turn is open: %+v", status, got)
		}
		stopPaneDead = func(*Instance) bool { return true }
		if got := ReadStop(f.inst, nil); got.Reason == StopNone || got.Text != "I sand the door first." {
			t.Fatalf("%s with its process gone: %+v", status, got)
		}
	}
}

func TestReadStop_NothingAskedYet(t *testing.T) {
	f := newStopFixture(t, "claude", "")
	if got := f.read(StatusIdle); got.Reason != StopNone {
		t.Fatalf("a session at its first prompt has not stopped: %+v", got)
	}
}

// A dialog no detector knows is still a prompt when the hook says so.
func TestReadStop_UnknownDialogTrustsTheHook(t *testing.T) {
	f := newStopFixture(t, "claude", "blocked")
	now := time.Now()
	hook := &HookStatus{Status: "waiting", Event: "PermissionRequest", PermissionPrompt: "Bash `sand door`", ReceivedAt: now.Add(-time.Minute), UpdatedAt: now}
	f.pane = "A new kind of dialog\n\n[ Allow ]  [ Deny ]\n"
	if stop, settled := readStop(f.inst, nil, stopEvidence{status: "waiting", hook: hook, now: now}); stop.Reason != StopBlocked || stop.Text != hook.PermissionPrompt || !settled {
		t.Fatalf("%+v, settled %v", stop, settled)
	}
}

// A quiet Codex turn whose pane cannot be read is still open.
func TestReadStop_QuietCodexWithAnUnreadablePane(t *testing.T) {
	f := newStopFixture(t, "codex", "blocked")
	quiet := time.Now().Add(-10 * quietTurn)
	if err := os.Chtimes(f.transcript, quiet, quiet); err != nil {
		t.Fatal(err)
	}
	stopPane = func(*Instance) (string, bool) { return "", false }
	if got := f.read(StatusWaiting); got.Reason != StopNone {
		t.Fatalf("its rollout says that the turn is open: %+v", got)
	}
}

// agyRest is agy's composer with nothing running.
const agyRest = "────────────────────────────────────────────────────────────\n>\n────────────────────────────────────────────────────────────\n? for shortcuts\n"

// Seen live: a refused prompt ended the turn, and the child was silent with no
// words.
func TestReadStop_RefusedPrompt(t *testing.T) {
	for tool, want := range map[string]string{
		"claude":      "A prompt was refused: Bash `sand --grit 80 door`\n\nI sand the door first.",
		"codex":       "Interrupted before it finished: `sand --grit 80 door`\n\nI sand the door first.",
		"antigravity": "A prompt was refused: command(sand --grit 80 door)\n\nI sand the door first.",
	} {
		t.Run(tool, func(t *testing.T) {
			f := newStopFixture(t, tool, "refused")
			f.pane = agyRest
			quiet := time.Now().Add(-2 * quietTurn)
			if err := os.Chtimes(f.transcript, quiet, quiet); err != nil {
				t.Fatal(err)
			}
			f.inst.Status = StatusWaiting
			stop, settled := readStop(f.inst, nil, stopEvidence{status: "waiting", now: time.Now()})
			if stop.Reason != StopSilent || stop.Text != want || !settled {
				t.Fatalf("got  %+v, settled %v\nwant %q", stop, settled, want)
			}
		})
	}
}

// agy's status can be read as idle while its log shows an open turn: the
// prompt it then draws must be looked for again.
func TestReadStop_AgyStillWorks(t *testing.T) {
	f := newStopFixture(t, "antigravity", "blocked")
	f.pane = agyRest
	ev := stopEvidence{status: "idle", now: time.Now()}
	if stop, settled := readStop(f.inst, nil, ev); stop.Reason != StopNone || settled {
		t.Fatalf("with a tool call open: %+v, settled %v", stop, settled)
	}
	f.pane = recordedStop(t, "antigravity-blocked.pane")
	if stop, _ := readStop(f.inst, nil, ev); stop.Reason != StopBlocked {
		t.Fatalf("with its prompt drawn: %+v", stop)
	}
}

// A finished session can still have an ask open: it stays on the owner's list.
func TestReadStop_DoneWithAnOpenAskNeedsTheOwner(t *testing.T) {
	stop := Stop{Reason: StopDone, Asks: []Ask{{Kind: "question", Text: "Which paint?"}}}
	if !stop.NeedsOwner("") || stop.NeedsOwner("p1") {
		t.Fatal("an open ask must need the owner, and only when there is no parent")
	}
	if stop.Asks = nil; stop.NeedsOwner("") {
		t.Fatal("a finished session with no open ask needs nobody")
	}
}
