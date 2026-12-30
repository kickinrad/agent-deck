package session

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Rework round 2 of PR 3487 (sealed review of cc454f93): unattended sends keep
// the messaging socket.

// F1: the heartbeat script's send runs with AGENTDECK_SEND_UNATTENDED=1, so
// under send_transport = "auto" its --require-input-prompt guard covers only a
// typed fallback and the beat takes the socket.
func TestRework2HeartbeatScriptSendRunsUnattended(t *testing.T) {
	home, _, run := heartbeatScriptHarness(t, `#!/bin/bash
while [ "$1" = "-p" ]; do shift 2; done
case "$1 $2" in
  "conductor status") echo '{"conductors": [{"heartbeat": true}]}' ;;
  "session show") echo '{"status": "waiting"}' ;;
  "conductor heartbeat-tick")
    if [[ "$5" != --commit-message=* ]]; then echo '[HEARTBEAT] x'; fi ;;
  "session send") printf '%s\n' "${AGENTDECK_SEND_UNATTENDED:-unset}" >> "$HOME/sendenv" ;;
esac
`)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "sendenv"))
	if err != nil {
		t.Fatalf("heartbeat never sent: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "1" {
		t.Fatalf("heartbeat send AGENTDECK_SEND_UNATTENDED = %q, want 1", got)
	}
}

// F1: the bridge heartbeat (both CLI call shapes) runs unattended; a chat
// send does not.
func TestRework2BridgeHeartbeatSendRunsUnattended(t *testing.T) {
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
        calls.append((list(cmd), kwargs.get("env")))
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
    sends = [env for cmd, env in calls if "send" in cmd]
    assert sends and all(env and env.get("AGENTDECK_SEND_UNATTENDED") == "1" for env in sends), (wait, calls)
    assert all(env.get("PATH") == bridge.os.environ.get("PATH") for env in sends), "inherited env kept"
    calls.clear()
    try:
        bridge.send_to_conductor("c", "m", profile="p", wait_for_reply=wait, response_timeout=5)
    except Exception:
        pass
    assert all(not env or "AGENTDECK_SEND_UNATTENDED" not in env for cmd, env in calls), ("chat sends are not unattended", calls)
print("OK")
`
	if out, err := osexec.Command(py, "-c", script, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
