package watcher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNtfyAdapter_MasksTopicAndBoundsPayload(t *testing.T) {
	const topic = "SecretTopic0123456789abcdefghij"
	hostile := "see " + topic + "\x1b[31m\r\x00 " + strings.Repeat("é", 5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		line, _ := json.Marshal(ntfyMessage{ID: "m1", Time: 1, Event: "message", Topic: topic, Title: "t " + topic, Message: hostile})
		fmt.Fprintf(w, "%s\n", line)
	}))
	defer srv.Close()

	a := &NtfyAdapter{}
	if err := a.Setup(context.Background(), AdapterConfig{Name: "argus-in", Settings: map[string]string{"topic": topic, "server": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events := make(chan Event, 1)
	done := make(chan error, 1)
	go func() { done <- a.Listen(ctx, events) }()
	evt := <-events
	cancel()
	<-done

	all := evt.Sender + evt.Subject + evt.Body + string(evt.RawPayload)
	if strings.Contains(all, topic) {
		t.Fatalf("topic leaked into the event: %s", all)
	}
	if want := "ntfy:argus-in@" + hostFromURL(srv.URL); evt.Sender != want {
		t.Errorf("Sender = %q, want %q", evt.Sender, want)
	}
	if strings.ContainsAny(evt.Subject+evt.Body, "\x1b\r\x00") {
		t.Errorf("control characters kept: %q", evt.Body)
	}
	if n := len([]rune(evt.Body)); n > ntfyMaxBodyRunes {
		t.Errorf("body has %d runes, cap %d", n, ntfyMaxBodyRunes)
	}
	if got := ConductorMessage(evt); !strings.Contains(got, "untrusted") {
		t.Errorf("delivery does not mark the text untrusted: %.80q", got)
	}
}
