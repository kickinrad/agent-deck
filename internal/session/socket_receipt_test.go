package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A socket message is durably recorded by Claude as a user record stamped with
// the frame's msg_id on origin (Claude Code 2.1.288). That record is the
// receipt the socket itself never sends.
const (
	receiptPeerRecord = `{"type":"user","isSidechain":false,"isMeta":true,"uuid":"peer-user","sessionId":"s1","message":{"role":"user","content":"Another Claude session sent a message:\nhello"},"origin":{"kind":"peer","msg_id":"msg-1"}}`
	receiptOtherRec   = `{"type":"user","isSidechain":false,"uuid":"other","sessionId":"s1","message":{"role":"user","content":"hello"},"origin":{"kind":"human"}}`
)

func writeReceiptTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAwaitSocketReceipt(t *testing.T) {
	cases := []struct {
		name   string
		lines  []string
		msgID  string
		window time.Duration
		want   bool
	}{
		{"record with the msg_id confirms", []string{receiptPeerRecord}, "msg-1", time.Second, true},
		{"zero window still reads what is already there", []string{receiptPeerRecord}, "msg-1", 0, true},
		{"zero window does not wait for a missing record", nil, "msg-1", 0, false},
		{"same text without the msg_id is not a receipt", []string{receiptOtherRec}, "msg-1", 50 * time.Millisecond, false},
		{"another send's msg_id is not a receipt", []string{receiptPeerRecord}, "msg-2", 50 * time.Millisecond, false},
		{"an empty msg_id never matches", []string{receiptOtherRec}, "", 50 * time.Millisecond, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeReceiptTranscript(t, tc.lines...)
			got, err := AwaitSocketReceipt(TurnQuery{Path: path, MsgID: tc.msgID}, tc.window, time.Millisecond)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got != tc.want {
				t.Fatalf("received = %v, want %v", got, tc.want)
			}
		})
	}
}

// A record that lands while the window is open (a message queued behind a
// running turn that Claude takes up at the next boundary) confirms it.
func TestAwaitSocketReceipt_RecordArrivesInsideWindow(t *testing.T) {
	path := writeReceiptTranscript(t, receiptOtherRec)
	go func() {
		time.Sleep(30 * time.Millisecond)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		_, _ = f.WriteString(receiptPeerRecord + "\n")
	}()
	got, err := AwaitSocketReceipt(TurnQuery{Path: path, MsgID: "msg-1"}, 2*time.Second, 5*time.Millisecond)
	if err != nil || !got {
		t.Fatalf("received = %v, err = %v; want true", got, err)
	}
}

// Only records at or after the pre-send cursor count: an older copy of the
// same msg_id cannot confirm a later send.
func TestAwaitSocketReceipt_HonoursCursor(t *testing.T) {
	path := writeReceiptTranscript(t, receiptPeerRecord)
	cursor, err := TranscriptCursor(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := AwaitSocketReceipt(TurnQuery{Path: path, MsgID: "msg-1", Cursor: cursor}, 0, time.Millisecond)
	if err != nil || got {
		t.Fatalf("received = %v, err = %v; want false before the cursor", got, err)
	}
}

func TestAwaitSocketReceipt_MissingTranscriptIsNotReceived(t *testing.T) {
	got, err := AwaitSocketReceipt(TurnQuery{Path: filepath.Join(t.TempDir(), "none.jsonl"), MsgID: "msg-1"}, 20*time.Millisecond, time.Millisecond)
	if err != nil || got {
		t.Fatalf("received = %v, err = %v; want false, nil", got, err)
	}
}

func TestAwaitSocketReceipt_TruncatedTranscriptIsAnError(t *testing.T) {
	path := writeReceiptTranscript(t, receiptOtherRec)
	_, err := AwaitSocketReceipt(TurnQuery{Path: path, MsgID: "msg-1", Cursor: 1 << 20}, 0, time.Millisecond)
	if err == nil {
		t.Fatal("a transcript shorter than the cursor must be an error, not a silent miss")
	}
}
