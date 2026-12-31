package session

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Seen live: agy was launched while the TUI's user was attached to a session.
// That TUI read no new sessions, so nothing ever took agy out of "starting",
// and none of its stops was reported.
func TestStops_LaunchedBesideATUIThatDoesNotKnowIt(t *testing.T) {
	inboxTestHome(t)
	const profile = "_test-beside-tui"
	storage, err := NewStorageWithProfile(profile)
	require.NoError(t, err)
	defer storage.Close()
	db := storage.GetDB()
	require.NoError(t, db.RegisterInstance(true))

	old := time.Now().Add(-time.Minute)
	fresh := &Instance{ID: "fresh", Title: "fresh", ProjectPath: t.TempDir(), GroupPath: DefaultGroupPath, Tool: "antigravity", Status: StatusStarting, CreatedAt: time.Now()}
	known := &Instance{ID: "known", Title: "known", ProjectPath: t.TempDir(), GroupPath: DefaultGroupPath, Tool: "antigravity", Status: StatusIdle, CreatedAt: old}
	lost := &Instance{ID: "lost", Title: "lost", ProjectPath: t.TempDir(), GroupPath: DefaultGroupPath, Tool: "antigravity", Status: StatusStarting, CreatedAt: old, LastStartedAt: old}
	require.NoError(t, storage.SaveWithGroups([]*Instance{fresh, known, lost}, nil))

	var probed []string
	verdict := StatusRunning
	orig := updateInstanceStatus.Load()
	t.Cleanup(func() { updateInstanceStatus.Store(orig) })
	updateInstanceStatus.Store(statusProbeFunc(func(inst *Instance) error {
		inst.mu.Lock()
		defer inst.mu.Unlock()
		probed, inst.Status = append(probed, inst.ID), verdict
		return nil
	}))
	pass := func(d *TransitionDaemon, want ...string) {
		t.Helper()
		probed = nil
		require.NoError(t, db.Heartbeat())
		d.syncProfile(profile)
		slices.Sort(probed)
		require.Equal(t, want, probed)
	}
	stored := func() string {
		rows, err := db.ReadAllStatuses()
		require.NoError(t, err)
		return rows["lost"].Status
	}

	d := NewTransitionDaemon()
	pass(d, "lost")
	require.Equal(t, "running", stored(), "the verdict must reach the database")
	verdict = StatusWaiting
	pass(d, "lost")
	require.Equal(t, "waiting", stored())
	require.Equal(t, "waiting", d.lastStatus[profile]["lost"])

	d = NewTransitionDaemon()
	pass(d, "lost") // a restarted daemon still knows that the TUI does not poll it

	// A TUI that starts later loads every session.
	require.NoError(t, db.UnregisterInstance())
	time.Sleep(1100 * time.Millisecond) // its start is stored in whole seconds
	require.NoError(t, db.RegisterInstance(true))
	probed = nil
	d.syncProfile(profile)
	require.Empty(t, probed)
}
