package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/comms"
	"github.com/asheshgoplani/agent-deck/internal/health"
	"github.com/asheshgoplani/agent-deck/internal/session"
)

func socketRes() sendDeliveryResult {
	return sendDeliveryResult{delivery: deliveryQueuedSocket, transport: "socket", socketMsgID: "msg-1"}
}

func TestConfirmSocketReceipt(t *testing.T) {
	q := session.TurnQuery{Path: "/x.jsonl", MsgID: "msg-1"}
	cases := []struct {
		name         string
		await        func(session.TurnQuery, time.Duration) (bool, error)
		wantAcked    bool
		wantDelivery string
	}{
		{"receipt seen", func(session.TurnQuery, time.Duration) (bool, error) { return true, nil }, true, deliveryQueuedSocket},
		{"no receipt in the window", func(session.TurnQuery, time.Duration) (bool, error) { return false, nil }, false, deliveryQueuedSocket},
		{"transcript unreadable", func(session.TurnQuery, time.Duration) (bool, error) { return false, errors.New("boom") }, false, deliveryQueuedSocket},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := confirmSocketReceipt(socketRes(), q, time.Second, tc.await)
			if got.socketAcknowledged != tc.wantAcked {
				t.Fatalf("socketAcknowledged = %v, want %v", got.socketAcknowledged, tc.wantAcked)
			}
			// The write outcome never changes: no receipt is not a failure, and
			// nothing here may trigger a tmux resend.
			if got.delivery != tc.wantDelivery {
				t.Fatalf("delivery = %q, want %q", got.delivery, tc.wantDelivery)
			}
		})
	}
}

func TestConfirmSocketReceipt_QueryAndWindowReachTheAwaiter(t *testing.T) {
	var gotQ session.TurnQuery
	var gotWindow time.Duration
	confirmSocketReceipt(socketRes(), session.TurnQuery{Path: "/x.jsonl", MsgID: "msg-1", Cursor: 7}, 3*time.Second,
		func(q session.TurnQuery, w time.Duration) (bool, error) { gotQ, gotWindow = q, w; return true, nil })
	if !gotQ.ReceiptOnly || gotQ.MsgID != "msg-1" || gotQ.Cursor != 7 {
		t.Fatalf("query = %+v, want receipt-only msg-1 at cursor 7", gotQ)
	}
	if gotWindow != 3*time.Second {
		t.Fatalf("window = %s, want 3s", gotWindow)
	}
}

func TestConfirmSocketReceipt_NotASocketSendIsUntouched(t *testing.T) {
	called := false
	res := sendDeliveryResult{delivery: deliverySubmitted, transport: "tmux"}
	got := confirmSocketReceipt(res, session.TurnQuery{Path: "/x"}, time.Second,
		func(session.TurnQuery, time.Duration) (bool, error) { called = true; return true, nil })
	if called || got.socketAcknowledged {
		t.Fatal("a tmux send must not consult the socket receipt")
	}
}

func TestConfirmSocketReceipt_NoTranscriptPathIsUnknown(t *testing.T) {
	called := false
	got := confirmSocketReceipt(socketRes(), session.TurnQuery{MsgID: "msg-1"}, time.Second,
		func(session.TurnQuery, time.Duration) (bool, error) { called = true; return true, nil })
	if called || got.socketAcknowledged {
		t.Fatal("with no transcript path there is nothing to read; the result stays unconfirmed")
	}
}

func TestSocketReceiptWindow(t *testing.T) {
	cases := []struct {
		name     string
		noWait   bool
		deadline time.Time
		min, max time.Duration
	}{
		{"--no-wait reads once", true, time.Time{}, 0, 0},
		{"default waits the fixed window", false, time.Time{}, socketReceiptWindowDefault, socketReceiptWindowDefault},
		{"a distant deadline keeps the window", false, time.Now().Add(time.Hour), socketReceiptWindowDefault, socketReceiptWindowDefault},
		{"a near deadline caps the window", false, time.Now().Add(time.Second), 0, time.Second},
		{"a passed deadline reads once", false, time.Now().Add(-time.Second), 0, 0},
		{"--no-wait with a deadline still reads once", true, time.Now().Add(time.Hour), 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := socketReceiptWindow(tc.noWait, tc.deadline); got < tc.min || got > tc.max {
				t.Fatalf("window = %s, want %s..%s", got, tc.min, tc.max)
			}
		})
	}
}

// A confirmed socket send is a confirmed send everywhere: --quiet stays silent
// and `session metrics` counts it confirmed with its ack time.
func TestSessionSendSocketReceipt_QuietAndMetrics(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	home, env := launchSocketFixture(t, "receipt")
	out, stderr, code := runAgentDeckEnv(t, home, "", env, "session", "send", "socket-wait",
		"--no-tag", "-q", "--timeout", "30s", "reply ok")
	if code != 0 || strings.TrimSpace(out+stderr) != "" {
		t.Fatalf("confirmed -q send must be silent: %d %q %q", code, out, stderr)
	}
	out, stderr, code = runAgentDeckEnv(t, home, "", env, "session", "metrics", "socket-wait", "--json", "--since", "1h")
	if code != 0 {
		t.Fatalf("metrics failed: %d %s %s", code, out, stderr)
	}
	var metrics struct {
		Sends struct {
			Confirmed   int      `json:"confirmed"`
			Unconfirmed int      `json:"unconfirmed"`
			AckP50      *float64 `json:"ack_p50_ms"`
		} `json:"sends"`
	}
	if err := json.Unmarshal([]byte(out), &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics.Sends.Confirmed != 1 || metrics.Sends.Unconfirmed != 0 || metrics.Sends.AckP50 == nil {
		t.Fatalf("sends = %s, want one confirmed with an ack time", out)
	}
}

// The receipt wait spends the shared --timeout; it is not added to it. The
// readiness wait already used part of the 4s here, so what is left after the
// write is under 3s; an uncapped window ends 3s or more after the frame.
func TestSessionSendSocketWait_ReceiptWindowWithinTimeout(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	home, env := launchSocketFixture(t, "silent")
	out, stderr, code := runAgentDeckEnv(t, home, "", env, "session", "send", "socket-wait",
		"--no-tag", "--wait", "--timeout", "4s", "--json", "reply ok")
	finished := time.Now()
	if code != 1 {
		t.Fatalf("an unanswered --wait must time out: %d %s %s", code, out, stderr)
	}
	info, err := os.Stat(filepath.Join(home, "socket-wait-frame"))
	if err != nil {
		t.Fatalf("fixture did not receive the message: %v (%s %s)", err, out, stderr)
	}
	if elapsed := finished.Sub(info.ModTime()); elapsed > 2800*time.Millisecond {
		t.Fatalf("--timeout 4s ran %s after the message was written", elapsed)
	}
}

func TestSendDeliveryResult_JSONFields_SocketReceipt(t *testing.T) {
	acked := socketRes()
	acked.socketAcknowledged = true
	f := acked.jsonFields()
	if f["acknowledged"] != true || f["confirmation"] != "confirmed" {
		t.Fatalf("acked fields = acknowledged %v, confirmation %v; want true, confirmed", f["acknowledged"], f["confirmation"])
	}
	if f["delivery"] != deliveryQueuedSocket || f["submitted"] != false {
		t.Fatalf("delivery/submitted = %v/%v; the write outcome must not change", f["delivery"], f["submitted"])
	}
	un := socketRes().jsonFields()
	if un["acknowledged"] != false || un["confirmation"] != "unknown" {
		t.Fatalf("unacked fields = acknowledged %v, confirmation %v; want false, unknown", un["acknowledged"], un["confirmation"])
	}
	failed := sendDeliveryResult{delivery: deliverySocketWriteFailed, transport: "socket"}.jsonFields()
	if failed["acknowledged"] != false || failed["confirmation"] != "failed" {
		t.Fatalf("failed fields = %v/%v; want false, failed", failed["acknowledged"], failed["confirmation"])
	}
}

// The metrics journal and the comms ledger both read a confirmed socket send as
// confirmed; an unconfirmed or failed one keeps its old outcome.
func TestSocketReceiptOutcome(t *testing.T) {
	acked := socketRes()
	acked.socketAcknowledged = true
	cases := []struct {
		name        string
		res         sendDeliveryResult
		err         error
		wantJournal string
		wantLedger  string
	}{
		{"receipt read", acked, nil, health.SendConfirmed, comms.StateLanded},
		{"no receipt", socketRes(), nil, health.SendUnconfirmed, comms.StateTyped},
		{"write failed", sendDeliveryResult{delivery: deliverySocketWriteFailed, transport: "socket"}, errors.New("boom"), health.SendFailed, comms.StateFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.res.journalOutcome(tc.err); got != tc.wantJournal {
				t.Fatalf("journal = %q, want %q", got, tc.wantJournal)
			}
			if got := ledgerDeliveryState(tc.res, tc.err); got != tc.wantLedger {
				t.Fatalf("ledger = %q, want %q", got, tc.wantLedger)
			}
		})
	}
}

func TestSocketSendSummary(t *testing.T) {
	acked := socketRes()
	acked.socketAcknowledged = true
	if got := socketSendSummary("conductor", acked); got != "Delivered message to 'conductor' (confirmed: it is in the session's transcript)" {
		t.Fatalf("acked summary = %q", got)
	}
	got := socketSendSummary("conductor", socketRes())
	want := "Wrote message to 'conductor' inbox (unconfirmed: not in its transcript yet; it takes the message up at the next turn boundary)"
	if got != want {
		t.Fatalf("unacked summary = %q, want %q", got, want)
	}
}
