package needsme

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

var t0 = time.Date(2026, 11, 17, 23, 0, 0, 0, time.UTC)

func fixed() time.Time { return t0 }

func ok(rows ...Row) func(context.Context) ([]Row, error) {
	return func(context.Context) ([]Row, error) { return rows, nil }
}

func ago(d time.Duration) string { return t0.Add(-d).Format(time.RFC3339) }

// asking is a stored stop with one open ask, d old. A zero time is unknown.
func asking(d time.Duration) *session.Stop {
	return &session.Stop{Reason: session.StopAsking, At: t0.Add(-d), Asks: []session.Ask{{Kind: session.AskQuestion, Text: "Which room?"}}}
}

func TestReason(t *testing.T) {
	ask := func(words ...string) *session.Stop {
		s := &session.Stop{Reason: session.StopAsking}
		for _, w := range words {
			s.Asks = append(s.Asks, session.Ask{Text: w})
		}
		return s
	}
	cases := []struct {
		stop *session.Stop
		want string
	}{
		{ask("Which room?"), "asks: Which room?"},
		{ask("Which room?", "Which wall?", "When?"), "asks: Which room? (and 2 more)"},
		{ask(), "asks a question"},
		{&session.Stop{Reason: session.StopBlocked, Text: "Bash `make demo`"}, "is blocked: Bash `make demo`"},
		{&session.Stop{Reason: session.StopBlocked}, "is blocked"},
		{ask("bad\x1b[31m\ntext"), "asks: bad[31m text"},
		{ask(strings.Repeat("家", 100)), "asks: " + strings.Repeat("家", 59) + "…"},
	}
	for _, c := range cases {
		if got := Reason(c.stop); got != c.want {
			t.Errorf("Reason(%+v) = %q, want %q", c.stop, got, c.want)
		}
	}
}

// The list is the sessions that ask or are blocked and report to nobody, not
// the ones whose status is waiting.
func TestCollectListsOnlyStopsForTheOwner(t *testing.T) {
	stop := func(r session.StopReason) *session.Stop { return &session.Stop{Reason: r, At: t0.Add(-time.Minute)} }
	child := asking(time.Minute)
	res := Collect(context.Background(), Options{Now: fixed, Sources: []Source{{Fetch: ok(
		Row{ID: "asks-on", Title: "a", Status: "running", Stop: asking(2 * time.Minute)},
		Row{ID: "blocked", Title: "b", Status: "waiting", Stop: stop(session.StopBlocked)},
		Row{ID: "child", Title: "c", Status: "waiting", Stop: child, ReportTargetID: "p1"},
		Row{ID: "done", Title: "d", Status: "waiting", Stop: stop(session.StopDone)},
		Row{ID: "failed", Title: "e", Status: "error", Stop: stop(session.StopFailed)},
		Row{ID: "silent", Title: "f", Status: "waiting", Stop: stop(session.StopSilent)},
		Row{ID: "old-host", Title: "g", Status: "waiting"},
		Row{ID: "archived", Title: "h", Status: "waiting", Stop: child, Archived: true},
	)}}})
	var ids []string
	for _, s := range res.Sessions {
		ids = append(ids, s.ID)
	}
	if got := strings.Join(ids, ","); got != "asks-on,blocked" {
		t.Fatalf("listed %s, want asks-on,blocked", got)
	}
}

func TestCollectSortsAndAnnotates(t *testing.T) {
	local := Source{Profile: "default", Fetch: ok(
		Row{ID: "a", Title: "alpha", Group: "team/alex", Profile: "default", Status: "waiting", Stop: asking(2 * time.Minute)},
		Row{ID: "d", Title: "unknown-since", Status: "waiting", Stop: &session.Stop{Reason: session.StopBlocked}},
	)}
	remote := Source{Host: "box1", Fetch: ok(
		Row{ID: "r", Title: "remote-one", Status: "running", Stop: asking(10 * time.Minute)},
	)}
	res := Collect(context.Background(), Options{Sources: []Source{local, remote}, Now: fixed})
	if res.Count != 3 || len(res.Sessions) != 3 {
		t.Fatalf("count = %d, sessions %+v", res.Count, res.Sessions)
	}
	if res.Sessions[0].ID != "r" || res.Sessions[1].ID != "a" || res.Sessions[2].ID != "d" {
		t.Fatalf("order = %v %v %v", res.Sessions[0].ID, res.Sessions[1].ID, res.Sessions[2].ID)
	}
	r := res.Sessions[0]
	if r.Host != "box1" || r.WaitingSeconds != 600 || r.Since != ago(10*time.Minute) || r.Status != "running" || r.Reason != "asks: Which room?" {
		t.Errorf("remote row = %+v", r)
	}
	a := res.Sessions[1]
	if a.Host != "" || a.Profile != "default" || a.Group != "team/alex" || a.WaitingSeconds != 120 {
		t.Errorf("local row = %+v", a)
	}
	if d := res.Sessions[2]; d.Since != "" || d.WaitingSeconds != 0 {
		t.Errorf("unknown since = %+v", d)
	}
	if res.Errors == nil || len(res.Errors) != 0 {
		t.Errorf("errors must be an empty list, got %#v", res.Errors)
	}
}

func TestCollectErrorsAreEntriesNotFailures(t *testing.T) {
	good := Source{Fetch: ok(Row{ID: "a", Title: "a", Stop: asking(time.Minute)})}
	bad := Source{Host: "box1", Fetch: func(context.Context) ([]Row, error) {
		return nil, errors.New("ssh command failed: exit status 255: ssh: connect to host 10.1.2.3 port 22: Connection refused")
	}}
	res := Collect(context.Background(), Options{Sources: []Source{good, bad}, Now: fixed})
	if res.Count != 1 || len(res.Errors) != 1 || res.Errors[0] != (HostError{Host: "box1", Error: "unreachable"}) {
		t.Fatalf("res = %+v", res)
	}
	if b, _ := json.Marshal(res.Errors); strings.Contains(string(b), "10.1.2.3") || strings.Contains(string(b), "ssh") {
		t.Errorf("raw ssh text leaked: %s", b)
	}
}

func TestCollectPerHostTimeout(t *testing.T) {
	slow := Source{Host: "slow", Fetch: func(ctx context.Context) ([]Row, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	fast := Source{Fetch: ok(Row{ID: "a", Title: "a", Stop: asking(0)})}
	start := time.Now()
	res := Collect(context.Background(), Options{Sources: []Source{slow, fast}, Timeout: 80 * time.Millisecond, Now: fixed})
	if time.Since(start) > 2*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	if res.Count != 1 || len(res.Errors) != 1 || res.Errors[0] != (HostError{Host: "slow", Error: "timeout"}) {
		t.Fatalf("res = %+v", res)
	}
}

func TestCollectRunsInParallel(t *testing.T) {
	mk := func(h string) Source {
		return Source{Host: h, Fetch: func(ctx context.Context) ([]Row, error) {
			time.Sleep(150 * time.Millisecond)
			return nil, nil
		}}
	}
	start := time.Now()
	Collect(context.Background(), Options{Sources: []Source{mk("a"), mk("b"), mk("c"), mk("d")}, Now: fixed})
	if d := time.Since(start); d > 400*time.Millisecond {
		t.Fatalf("serial? took %v", d)
	}
}

func TestCollectNoSourcesAndDedup(t *testing.T) {
	res := Collect(context.Background(), Options{Now: fixed})
	if res.Count != 0 || res.Sessions == nil || res.Errors == nil {
		t.Fatalf("empty = %#v", res)
	}
	row := Row{ID: "x", Title: "x", Stop: asking(0), Profile: "p"}
	res = Collect(context.Background(), Options{Sources: []Source{{Profile: "p", Fetch: ok(row, row)}}, Now: fixed})
	if res.Count != 1 {
		t.Errorf("duplicate row counted twice: %d", res.Count)
	}
}

func TestLine(t *testing.T) {
	s := Session{Title: "alpha", Host: "box1", Reason: "asks a question", WaitingSeconds: 125}
	if got, want := Line(s), "alpha [box1]: asks a question, waiting 2m"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	s = Session{Title: "b", Reason: "waiting for you"}
	if got, want := Line(s), "b: waiting for you"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	s.WaitingSeconds = 45
	if got, want := Line(s), "b: waiting for you, waiting 45s"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	s.WaitingSeconds = 7300
	if got, want := Line(s), "b: waiting for you, waiting 2h"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestCollectLocalErrorsNameProfileNotHost(t *testing.T) {
	timeoutSrc := func(p string) Source {
		return Source{Profile: p, Fetch: func(ctx context.Context) ([]Row, error) { <-ctx.Done(); return nil, ctx.Err() }}
	}
	res := Collect(context.Background(), Options{Sources: []Source{timeoutSrc("work"), timeoutSrc("play"),
		{Profile: "bulk", Fetch: func(context.Context) ([]Row, error) { return nil, ErrBadReply }},
		{Host: "local", Fetch: func(context.Context) ([]Row, error) { return nil, ErrBadReply }},
	}, Timeout: 50 * time.Millisecond, Now: fixed})
	got := map[HostError]bool{}
	for _, e := range res.Errors {
		got[e] = true
	}
	for _, w := range []HostError{
		{Host: "", Profile: "work", Error: "timeout"}, {Host: "", Profile: "play", Error: "timeout"},
		{Host: "", Profile: "bulk", Error: "bad-reply"}, {Host: "local", Error: "bad-reply"},
	} {
		if !got[w] {
			t.Errorf("missing %+v in %+v", w, res.Errors)
		}
	}
}

func TestLineForErrors(t *testing.T) {
	if got := ErrorLine(HostError{Host: "box1", Error: "timeout"}); got != "box1: timeout" {
		t.Errorf("got %q", got)
	}
	if got := ErrorLine(HostError{Profile: "work", Error: "failed"}); got != "this machine (profile work): failed" {
		t.Errorf("got %q", got)
	}
}

func TestReasonOfAFinishedSessionIsItsOpenAsk(t *testing.T) {
	stop := asking(time.Minute)
	stop.Reason, stop.Text = session.StopDone, "All done."
	if got := Reason(stop); got != "asks: Which room?" {
		t.Fatalf("Reason = %q", got)
	}
}
