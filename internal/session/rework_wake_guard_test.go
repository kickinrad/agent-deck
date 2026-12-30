package session

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Rework round 1 of PR 3487: heartbeat sends are input-prompt guarded. The
// retry of a refused wake is in inbox_owed_wakes_test.go.

func reworkWaitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// wakeRefusalErr is the error of a `session send` child that exited with a
// status, as *exec.ExitError reports it.
type wakeRefusalErr int

func (e wakeRefusalErr) Error() string { return "exit status " + strconv.Itoa(int(e)) }
func (e wakeRefusalErr) ExitCode() int { return int(e) }

func TestReworkHeartbeatScriptSendIsInputPromptGuarded(t *testing.T) {
	home, conductorDir, run := heartbeatScriptHarness(t, `#!/bin/bash
while [ "$1" = "-p" ]; do shift 2; done
case "$1 $2" in
  "conductor status") echo '{"conductors": [{"heartbeat": true}]}' ;;
  "session show") echo '{"status": "waiting"}' ;;
  "conductor heartbeat-tick")
    if [[ "$5" != --commit-message=* ]]; then echo '[HEARTBEAT] x'; fi ;;
  "session send") printf '%s\n' "$*" >> "$HOME/sendargs" ;;
esac
`)
	_ = conductorDir
	if err := run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "sendargs"))
	if err != nil {
		t.Fatalf("heartbeat never sent: %v", err)
	}
	if !slices.Contains(strings.Fields(string(data)), "--require-input-prompt") {
		t.Fatalf("heartbeat send lacks --require-input-prompt: %s", data)
	}
}

func TestReworkBridgeHeartbeatSendIsInputPromptGuarded(t *testing.T) {
	py := findPython3()
	if py == "" {
		t.Skip("python3 not found")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bridge.py"), []byte(conductorBridgePy), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `
import sys, types
sys.modules.setdefault("toml", types.SimpleNamespace(load=lambda *a, **k: {}))
sys.path.insert(0, sys.argv[1])
import bridge
calls = []
class FakePopen:
    pid = 0
    returncode = 0
    def __init__(self, cmd, **kwargs):
        calls.append(list(cmd))
    def communicate(self, input=None, timeout=None):
        return '{"success": true, "completion": "complete", "content": "ok"}', ""
bridge.subprocess.Popen = FakePopen
bridge.get_session_status = lambda *a, **k: "idle"
for wait in (False, True):
    calls.clear()
    try:
        bridge.send_to_conductor("c", "m", profile="p", wait_for_reply=wait, response_timeout=5, source="heartbeat:c", require_input_prompt=True)
    except Exception:
        pass
    sends = [c for c in calls if "send" in c]
    assert sends and all("--require-input-prompt" in c for c in sends), (wait, calls)
    calls.clear()
    try:
        bridge.send_to_conductor("c", "m", profile="p", wait_for_reply=wait, response_timeout=5)
    except Exception:
        pass
    assert all("--require-input-prompt" not in c for c in calls), "chat sends stay unguarded"
print("OK")
`
	if out, err := osexec.Command(py, "-c", script, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
