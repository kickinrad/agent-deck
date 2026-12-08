package session

import (
	"os"
	"path/filepath"
	"slices"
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

// Dispatch launches a child with its own command: the configured wrapper by
// its bare name, behind `env` with the launch's variables, with flags after
// it. The child boots like any other launch, so the parent gets the
// fresh-start info line. A prefix that moves Claude's config dir moves the
// hooks out of the dir the guard checks, so that launch is delivered as
// before, as is one that resumes a conversation.
func TestDispatchCommandLaunchSendsFreshStartLineNotUrgentIdle(t *testing.T) {
	const dispatch = "env DISPATCH_LAUNCH_TARGET=specialist:infra-operator agent-deck-claude --model sonnet --effort medium --agent infra-operator"
	cases := map[string]struct {
		command string
		fresh   bool
	}{
		"dispatch command shape":       {dispatch, true},
		"env -u then the wrapper path": {"env -u FOO {bin}/agent-deck-claude --agent x", true},
		"bare claude behind env":       {"env A=1 claude --model sonnet", true},
		"prefix sets CLAUDE_CONFIG_DIR": {
			"env CLAUDE_CONFIG_DIR=/elsewhere agent-deck-claude --agent x", false},
		"prefix unsets CLAUDE_CONFIG_DIR": {"env -u CLAUDE_CONFIG_DIR agent-deck-claude", false},
		"resumes a conversation":          {"env A=1 agent-deck-claude --resume abc", false},
		"another program":                 {"env A=1 other-wrapper --agent x", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newTurnTestFixture(t)
			home := os.Getenv("HOME")
			installClaudeHooks(t, home)
			bin := t.TempDir()
			for _, prog := range []string{"agent-deck-claude", "other-wrapper"} {
				if err := os.WriteFile(filepath.Join(bin, prog), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			writeConfigTOML(t, home, "[claude]\ncommand = \""+filepath.Join(bin, "agent-deck-claude")+"\"\n")
			ClearUserConfigCache()
			t.Cleanup(ClearUserConfigCache)

			f.child.Command = strings.ReplaceAll(tc.command, "{bin}", bin)
			f.child.buildClaudeCommand(f.child.Command)
			noteFreshStart(f.child, time.Now().Add(-time.Second))

			st := stubRestartPIDs(t)
			st.substate = string(SubstateIdleAtEmptyPrompt)
			st.hook = sessionStartNow()
			f.observeAllPaths(f.idle())

			got := f.pending(t)
			if tc.fresh {
				if strings.Join(got, "\n") != freshStartLine {
					t.Fatalf("parent records for the launch boot of %q:\n got %q\nwant %q", f.child.Command, got, []string{freshStartLine})
				}
				return
			}
			if len(got) == 0 || slices.ContainsFunc(got, func(r string) bool { return !strings.HasPrefix(r, "urgent: ") }) {
				t.Fatalf("launch of %q must be delivered as before (urgent idle), got %q", f.child.Command, got)
			}
		})
	}
}
