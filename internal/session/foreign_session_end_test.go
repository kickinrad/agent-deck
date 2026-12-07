package session

// A running child's parent got urgent running -> error records while the child
// was busy in a slow shell command (kickinrad/agent-deck#28).
//
// The slow command ran a nested agent CLI (`claude -p`, `agy -p`) in the
// child's pane. The nested CLI inherits AGENTDECK_INSTANCE_ID, so its hooks
// write the child's hook status file. Its non-terminal hooks were already
// rejected as foreign (issue #1729), but its SessionEnd ("dead") skipped those
// checks: the child read error until its own next hook, and the daemon sent
// the parent an error record each time a nested run ended.
//
// The tests drive the notify daemon the way issue #2853's do: a parent, a
// child whose pane runs a slow command, and hook files written as the hook
// handler writes them.

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const foreignEndOwnSession = "own-session-28"

// writeHookWithCwd writes the child's hook status file the way the hook
// handler does, with the session id and cwd the hook payload reported.
func writeHookWithCwd(t *testing.T, instanceID, status, event, sessionID, cwd string, at time.Time) {
	t.Helper()
	dir := GetHooksDir()
	require.NoError(t, os.MkdirAll(dir, 0o700))
	body := fmt.Sprintf(`{"status":%q,"session_id":%q,"event":%q,"cwd":%q,"ts":%d}`,
		status, sessionID, event, cwd, at.Unix())
	require.NoError(t, os.WriteFile(filepath.Join(dir, instanceID+".json"), []byte(body), 0o600))
}

// startSlowCommandChild saves a parent and a running Claude child whose pane
// runs a slow shell command, and returns the parent, the child and a pass
// function that runs one daemon poll and returns the child's status.
func startSlowCommandChild(t *testing.T, profile string) (*Instance, *Instance, func() string) {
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
	child.ClaudeSessionID = foreignEndOwnSession
	child.TmuxSocketName = "fse28-" + child.ID
	child.tmuxSession.SocketName = child.TmuxSocketName
	t.Cleanup(func() { _ = child.Kill() })

	// The child's Bash tool is running a slow command.
	require.NoError(t, child.tmuxSession.Start(`sh -c 'printf "Claude Code stub\n> "; exec sleep 3600'`))
	recordInstanceSpawn(child.ID)
	stamp, err := instanceSpawnStampPath(child.ID)
	require.NoError(t, err)
	began := time.Now().Add(-time.Minute)
	require.NoError(t, os.Chtimes(stamp, began, began))
	child.Status = StatusRunning
	child.markStarted()
	require.NoError(t, storage.SaveWithGroups([]*Instance{parent, child}, nil))

	pass := func() string {
		t.Helper()
		d.syncProfile(profile)
		return d.lastStatus[profile][child.ID]
	}
	writeHookWithCwd(t, child.ID, "running", "PreToolUse", foreignEndOwnSession, child.ProjectPath, time.Now())
	require.Equal(t, string(StatusRunning), pass(), "the child must read running while its command runs")
	return parent, child, pass
}

func errorRecords(t *testing.T, parentID string) []TransitionNotificationEvent {
	t.Helper()
	var out []TransitionNotificationEvent
	for _, ev := range readInboxLines(t, parentID) {
		if normalizeStatusString(ev.ToStatus) == string(StatusError) {
			out = append(out, ev)
		}
	}
	return out
}

// A nested agent run inside the child's slow command starts and ends. Its
// SessionEnd is not the child's: the child stays out of error and the parent
// gets no error record.
func TestForeignSessionEnd_RunningChildSendsNoErrorRecord(t *testing.T) {
	parent, child, pass := startSlowCommandChild(t, "_test-fse28-foreign")

	nestedCwd := t.TempDir() // a nested `claude -p` runs from its own folder
	const nestedSession = "nested-claude-p-session"
	writeHookWithCwd(t, child.ID, "running", "UserPromptSubmit", nestedSession, nestedCwd, time.Now())
	require.NotEqual(t, string(StatusError), pass(), "nested run started")
	writeHookWithCwd(t, child.ID, "dead", "SessionEnd", nestedSession, nestedCwd, time.Now())

	var seen []string
	for i := 0; i < 3; i++ {
		seen = append(seen, pass())
	}
	require.Empty(t, errorRecords(t, parent.ID), "the parent got an error record for a running child")
	require.NotContains(t, seen, string(StatusError), "the child read error after the nested run's SessionEnd")
}

// The child's own process exits with a failure: its own SessionEnd lands and
// its pane is gone. The parent still gets the error record.
func TestForeignSessionEnd_ChildFailureStillSendsErrorRecord(t *testing.T) {
	parent, child, pass := startSlowCommandChild(t, "_test-fse28-own")

	require.NoError(t, child.tmuxSession.Kill())
	writeHookWithCwd(t, child.ID, "dead", "SessionEnd", foreignEndOwnSession, child.ProjectPath, time.Now())

	require.Equal(t, string(StatusError), pass(), "the child's own exit must read error")
	records := errorRecords(t, parent.ID)
	require.Len(t, records, 1, "the parent must get one error record for the child's failure")
	require.Equal(t, string(StatusRunning), normalizeStatusString(records[0].FromStatus))
}
