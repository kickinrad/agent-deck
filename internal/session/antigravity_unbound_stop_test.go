package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Seen live: agy was launched beside an open TUI and nobody stored its
// conversation, so the daemon never found its log.
func TestStops_UnboundAgyIsFoundFromItsProcess(t *testing.T) {
	s, i := startLiveAgy(t)
	switchLiveAgy(t, i, "conv-new")
	require.NoError(t, s.GetDB().WriteAntigravitySessionBinding(i.ID, "", time.Time{}))
	require.NoError(t, i.GetTmuxSession().UnsetEnvironment("ANTIGRAVITY_SESSION_ID"))
	in := reloadLiveAgy(t, s)
	require.Empty(t, in.AntigravitySessionID)
	logs := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "brain", "conv-new", ".system_generated", "logs")
	require.NoError(t, os.MkdirAll(logs, 0o700))
	body := strings.NewReplacer("SID", "conv-new").Replace(recordedStop(t, "antigravity-silent.jsonl"))
	require.NoError(t, os.WriteFile(filepath.Join(logs, "transcript.jsonl"), []byte(body), 0o600))

	d := &TransitionDaemon{}
	stop := d.readStopOnce("default", in, nil, stopEvidence{status: "idle", now: time.Now()}).Stop
	require.Equal(t, StopSilent, stop.Reason)
	require.Contains(t, stop.Text, "One coat is on.")
	require.Equal(t, "conv-new", reloadLiveAgy(t, s).AntigravitySessionID, "the daemon must store what it found")
}
