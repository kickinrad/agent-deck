package triggers

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/statedb"
)

// fakeSystemctl swaps the systemctl runner and records each call's argv.
func fakeSystemctl(t *testing.T, out string, err error) *[]string {
	t.Helper()
	var calls []string
	prev := systemctlUser
	systemctlUser = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte(out), err
	}
	t.Cleanup(func() { systemctlUser = prev })
	return &calls
}

// retiredFixture fires one trigger of each sort at session s1. Rows list by
// id, so the two candidates are asked about as gone, then watch@alpha.
func retiredFixture(t *testing.T) *statedb.StateDB {
	t.Helper()
	db, err := statedb.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	push := func(src Source, host string) {
		t.Helper()
		if err := Record(db, "default", host, Fire{Source: src, Target: "inbox", SessionID: "s1", Outcome: OutcomeDelivered}); err != nil {
			t.Fatal(err)
		}
	}
	push(Source{Kind: KindSystemd, Name: "gone", Inferred: true}, "here")
	push(Source{Kind: KindSystemd, Name: "watch@alpha", Inferred: true}, "here")
	push(Source{Kind: KindSystemd, Name: "labeled"}, "here")
	push(Source{Kind: KindSystemd, Name: "elsewhere", Inferred: true}, "other")
	push(Source{Kind: KindCron, Name: "nightly", Inferred: true}, "here")
	return db
}

func retiredIDs(views []View) []string {
	var out []string
	for _, v := range views {
		if v.Retired {
			out = append(out, v.ID)
		}
	}
	return out
}

func TestLoadRetiresGoneInferredSystemdUnits(t *testing.T) {
	db := retiredFixture(t)
	calls := fakeSystemctl(t, "LoadState=not-found\n\nLoadState=loaded\n", nil)
	views, err := Load(db, nil, "here", modelNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := retiredIDs(views); !slices.Equal(got, []string{"systemd:gone"}) {
		t.Fatalf("retired = %v, want only systemd:gone", got)
	}
	want := []string{"show -p LoadState -- gone.service watch@alpha.service"}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls = %v, want %v", *calls, want)
	}
	for _, v := range (Filter{}).Apply(views) {
		if v.ID == "systemd:gone" {
			t.Fatal("retired row is in the default list")
		}
	}
	if all := (Filter{All: true}).Apply(views); len(all) != len(views) {
		t.Fatalf("--all kept %d of %d rows", len(all), len(views))
	}
	if got := Badges(views)["s1"].Count; got != 4 {
		t.Fatalf("badge count = %d, want 4 (retired row not counted)", got)
	}
}

func TestLoadKeepsRowsWhenSystemdCannotSay(t *testing.T) {
	db := retiredFixture(t)
	for name, c := range map[string]struct {
		out string
		err error
	}{
		"no systemctl":     {"", errors.New("executable file not found")},
		"failed call":      {"LoadState=not-found\n\nLoadState=not-found\n", errors.New("exit status 1")},
		"short answer":     {"LoadState=not-found\n", nil},
		"unexpected shape": {"what\n\nnow\n", nil},
		"masked and error": {"LoadState=masked\n\nLoadState=error\n", nil},
	} {
		fakeSystemctl(t, c.out, c.err)
		views, err := Load(db, nil, "here", modelNow)
		if err != nil {
			t.Fatal(err)
		}
		if got := retiredIDs(views); got != nil {
			t.Errorf("%s: retired = %v, want none", name, got)
		}
	}
}
