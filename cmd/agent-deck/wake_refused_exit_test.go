package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// A wake line refused before the send chose how to reach the target typed
// nothing: the daemon must hear that it is still owed.

func TestWakeRefusedByTheBudgetIsStillOwed(t *testing.T) {
	home, id := budgetHome(t, "[costs.budgets]\nenforce = true\ndaily_limit = 1.0\n", 5)
	stdout, stderr, code := runAgentDeckEnv(t, home, "", []string{session.MachineSendEnv + "=1"}, "session", "send", id, "wake up", "--no-wait", "--no-tag")
	if code != session.WakeRefusedExitCode || !strings.Contains(stdout+stderr, "budget exceeded") {
		t.Fatalf("exit %d, want %d; stdout %s stderr %s", code, session.WakeRefusedExitCode, stdout, stderr)
	}
}

func TestWakeRefusedByTheCodexLockIsStillOwed(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, ".local", "share"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	inst, storage := newIssue2549Instance(t, root, "ch_support_test", "busy-codex")
	if err := storage.SaveWithGroups([]*session.Instance{inst}, nil); err != nil {
		t.Fatal(err)
	}
	startRotatedCodexPane(t, root, filepath.Join(root, "codex"), inst, issue2549OldThread, issue2549OldThread)
	lock, err := session.AcquireCodexAcceptanceLock(issue2549OldThread, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	stdout, stderr, code := runAgentDeckEnv(t, root, "", []string{session.MachineSendEnv + "=1", "AGENTDECK_PROFILE=ch_support_test"}, "session", "send", inst.ID, "wake up", "--no-wait", "--no-tag", "--timeout=100ms")
	if code != session.WakeRefusedExitCode || strings.Contains(stdout+stderr, "not found") {
		t.Fatalf("exit %d, want %d; stdout %s stderr %s", code, session.WakeRefusedExitCode, stdout, stderr)
	}
}
