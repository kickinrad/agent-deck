package statedb

import (
	"strings"
	"testing"
)

func TestMaskNtfyTopic(t *testing.T) {
	const topic = "OldTopic0123456789"
	e := WatcherEventRow{Sender: "ntfy:" + topic + "@ntfy.sh", Subject: "re " + topic, Body: topic}
	maskNtfyTopic(&e, "argus-in")
	if e.Sender != "ntfy:argus-in@ntfy.sh" || strings.Contains(e.Subject+e.Body, topic) {
		t.Fatalf("topic kept: %+v", e)
	}
	maskNtfyTopic(&e, "argus-in")
	if e.Sender != "ntfy:argus-in@ntfy.sh" {
		t.Fatalf("masked twice: %q", e.Sender)
	}
}
