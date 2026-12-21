package main

import (
	"errors"
	"testing"
	"time"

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
	if got := socketReceiptWindow(true); got != 0 {
		t.Fatalf("--no-wait window = %s, want 0 (one read, no waiting)", got)
	}
	if got := socketReceiptWindow(false); got <= 0 || got > 5*time.Second {
		t.Fatalf("default window = %s, want a short bounded wait", got)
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
