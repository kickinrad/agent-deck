package needsme

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

func TestRemoteFetchErrorUsesTheParseSentinel(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{name: "wrapped sentinel is bad-reply", err: fmt.Errorf("fetch: %w", session.ErrRemoteSessionsParse), want: ErrBadReply},
		{name: "same words without the sentinel is not", err: errors.New("failed to parse remote sessions: x"), want: nil},
		{name: "ssh failure passes through", err: errors.New("exit status 255"), want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := remoteFetchError(tc.err)
			if tc.want != nil {
				if !errors.Is(got, tc.want) {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
				return
			}
			if errors.Is(got, ErrBadReply) {
				t.Fatalf("got bad-reply for %v", tc.err)
			}
		})
	}
}

// A remote row keeps its stop and report target, so remote sessions are on
// the list too, with their place in the longest-first order.
func TestRemoteRowsCarryStop(t *testing.T) {
	rows := remoteRows([]session.RemoteSessionInfo{{ID: "r1", Title: "t", Stop: asking(0), ReportTargetID: "p1"}}, "work")
	if len(rows) != 1 || rows[0].Stop == nil || rows[0].ReportTargetID != "p1" || rows[0].Profile != "work" {
		t.Fatalf("rows = %+v", rows)
	}
}

// F1 / N6: longest waiting first from the stop's time; a time in the future
// (a skewed or hostile remote clock) counts as unknown, never first.
func TestCollectLongestFirstAndFutureIgnored(t *testing.T) {
	rows := []Row{
		{ID: "a", Title: "a", Stop: asking(time.Minute)},
		{ID: "b", Title: "b", Stop: asking(30 * time.Minute)},
		{ID: "c", Title: "c", Stop: asking(-10 * time.Hour)},
		{ID: "d", Title: "d", Stop: &session.Stop{Reason: session.StopBlocked}},
	}
	res := Collect(context.Background(), Options{Now: fixed, Sources: []Source{
		{Host: "box1", Fetch: func(context.Context) ([]Row, error) { return rows, nil }},
	}})
	var order []string
	for _, s := range res.Sessions {
		order = append(order, s.ID)
	}
	if got := strings.Join(order, ","); got != "b,a,c,d" {
		t.Fatalf("order %s, want b,a,c,d", got)
	}
	if res.Sessions[0].WaitingSeconds != 1800 || res.Sessions[0].Since != ago(30*time.Minute) {
		t.Fatalf("first = %+v", res.Sessions[0])
	}
	if c := res.Sessions[2]; c.Since != "" || c.WaitingSeconds != 0 {
		t.Fatalf("future time kept: %+v", c)
	}
}
