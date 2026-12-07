package session

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const nestedRunOwnSession = "own-session-nested-run"

func writeChildHookFile(t *testing.T, instanceID, status, event, sessionID, cwd string) {
	t.Helper()
	dir := GetHooksDir()
	require.NoError(t, os.MkdirAll(dir, 0o700))
	body := fmt.Sprintf(`{"status":%q,"session_id":%q,"event":%q,"cwd":%q,"ts":%d}`,
		status, sessionID, event, cwd, time.Now().Unix())
	require.NoError(t, os.WriteFile(filepath.Join(dir, instanceID+".json"), []byte(body), 0o600))
}

// nestedRunFixture is a running Claude child of an idle parent, watched by a
// transition daemon. pass runs one daemon pass and returns the child's status.
type nestedRunFixture struct {
	parent, child *Instance
	pass          func() string
}

func newNestedRunFixture(t *testing.T, profile string) nestedRunFixture {
	t.Helper()
	skipIfNoTmuxBinary(t)
	t.Setenv("TMUX", "")
	d, storage := bootstrapDaemonProfile(t, profile)
	t.Cleanup(d.Flush)
	ResetInboxFingerprintCacheForTest()
	t.Cleanup(ResetInboxFingerprintCacheForTest)

	parent := NewInstanceWithTool("parent", t.TempDir(), "claude")
	parent.CreatedAt = time.Now().Add(-time.Minute)
	parent.Status = StatusIdle
	child := NewInstanceWithTool("child", t.TempDir(), "claude")
	child.CreatedAt = time.Now().Add(-time.Minute)
	child.ParentSessionID = parent.ID
	child.ClaudeSessionID = nestedRunOwnSession
	child.TmuxSocketName = "nrun-" + child.ID
	child.tmuxSession.SocketName = child.TmuxSocketName
	t.Cleanup(func() { _ = child.Kill() })

	require.NoError(t, child.tmuxSession.Start(`sh -c 'printf "Claude Code stub\n✻ Running… (esc to interrupt)\n"; exec sleep 3600'`))
	recordInstanceSpawn(child.ID)
	stamp, err := instanceSpawnStampPath(child.ID)
	require.NoError(t, err)
	began := time.Now().Add(-time.Minute)
	require.NoError(t, os.Chtimes(stamp, began, began))
	child.Status = StatusRunning
	child.markStarted()
	require.NoError(t, storage.SaveWithGroups([]*Instance{parent, child}, nil))

	f := nestedRunFixture{parent: parent, child: child}
	f.pass = func() string {
		t.Helper()
		d.syncProfile(profile)
		return d.lastStatus[profile][child.ID]
	}
	writeChildHookFile(t, child.ID, "running", "PreToolUse", nestedRunOwnSession, child.ProjectPath)
	require.Equal(t, string(StatusRunning), f.pass(), "the child must read running while its command runs")
	return f
}

// parentWaitingRecords returns the waiting records in the parent's inbox.
func (f nestedRunFixture) parentWaitingRecords(t *testing.T) []TransitionNotificationEvent {
	t.Helper()
	var waiting []TransitionNotificationEvent
	for _, ev := range readInboxLines(t, f.parent.ID) {
		if normalizeStatusString(ev.ToStatus) == string(StatusWaiting) {
			waiting = append(waiting, ev)
		}
	}
	return waiting
}

// A slow shell command in a running child's pane runs a nested `claude -p`
// from another folder. It inherits AGENTDECK_INSTANCE_ID, so its SessionStart
// and Stop land in the child's hook file. UpdateHookStatus rejects them as
// foreign (#1729), and the daemon's own read of the hook file must too: the
// parent gets no waiting record for a child that is still running.
func TestNestedClaudeRunHookSendsParentNoWaitingRecord(t *testing.T) {
	for _, event := range []string{"SessionStart", "Stop"} {
		t.Run(event, func(t *testing.T) {
			f := newNestedRunFixture(t, "nested-run-"+event)

			writeChildHookFile(t, f.child.ID, "waiting", event, "nested-claude-p-session", t.TempDir())
			var seen []string
			for range 3 {
				seen = append(seen, f.pass())
			}

			t.Logf("child statuses after the nested hook: %v", seen)
			require.Empty(t, f.parentWaitingRecords(t), "the parent got a waiting record for a running child")
			require.NotContains(t, seen, string(StatusWaiting), "the child read waiting after the nested run's %s", event)
		})
	}
}

// The foreign-session check must not swallow the child's own turn end: its
// Stop, from its own session in its own folder, still sends the parent a
// waiting record.
func TestChildOwnTurnEndStillSendsParentWaitingRecord(t *testing.T) {
	f := newNestedRunFixture(t, "own-turn-end")

	writeChildHookFile(t, f.child.ID, "waiting", "Stop", nestedRunOwnSession, f.child.ProjectPath)
	var seen []string
	for range 3 {
		seen = append(seen, f.pass())
	}

	t.Logf("child statuses after its own Stop: %v", seen)
	require.Contains(t, seen, string(StatusWaiting), "the child never read waiting after its own Stop")
	require.NotEmpty(t, f.parentWaitingRecords(t), "the parent got no waiting record for the child's own turn end")
}
