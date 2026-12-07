package session

import (
	"os"
	"strings"
	"testing"
	"time"
)

// A child whose [claude] command is a wrapper script (not a binary named
// claude) sits at its empty prompt about a second after launch, before its
// kickoff is typed. The parent must get the fresh-start info line, not an
// urgent idle record for a child that is about to start work.
func TestWrapperCommandLaunchSendsFreshStartLineNotUrgentIdle(t *testing.T) {
	f := newTurnTestFixture(t)
	home := os.Getenv("HOME")
	installClaudeHooks(t, home)
	writeConfigTOML(t, home, "[claude]\ncommand = \"/home/user/.local/bin/agent-deck-claude\"\n")
	ClearUserConfigCache()
	t.Cleanup(ClearUserConfigCache)

	cmd := f.child.buildClaudeCommand("claude")
	if !strings.Contains(cmd, "--session-id") {
		t.Fatalf("precondition: a fresh launch, got %s", cmd)
	}
	noteFreshStart(f.child, time.Now().Add(-time.Second))

	st := stubRestartPIDs(t)
	st.substate = string(SubstateIdleAtEmptyPrompt)
	st.hook = sessionStartNow()
	f.observeAllPaths(f.idle())

	if got := f.pending(t); strings.Join(got, "\n") != freshStartLine {
		t.Fatalf("parent records for the launch boot:\n got %q\nwant %q", got, []string{freshStartLine})
	}
}
