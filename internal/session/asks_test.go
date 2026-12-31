package session

import (
	"reflect"
	"testing"
	"time"
)

// The cases of Deck's server/asks.test.ts, so both readers agree.

func said(body string) askRow {
	return askRow{Body: body, At: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)}
}
func told(body string) askRow { return askRow{User: true, Body: body} }

func openTexts(rows []askRow, reportsTo string, working bool) []string {
	out := []string{}
	for _, a := range openAsks(rows, reportsTo, working) {
		out = append(out, a.Text)
	}
	return out
}

func TestAskGrammar(t *testing.T) {
	for _, c := range []struct {
		body string
		want []Ask
	}{
		{"ASK question: Which paint? [Oil | Water]", []Ask{{"question", "Which paint?", []string{"Oil", "Water"}}}},
		{"ASK approval: Merge it?", []Ask{{"approval", "Merge it?", []string{"Yes", "No"}}}},
		{"ASK approval: Merge it? [Merge | Not yet]", []Ask{{"approval", "Merge it?", []string{"Merge", "Not yet"}}}},
		{"ASK task: Plug in the sensor", []Ask{{"task", "Plug in the sensor", []string{"Done"}}}},
		{"**ASK question:** Read [the plan](https://x.test/a)", []Ask{{"question", "Read the plan", []string{}}}},
		{"ASK review: See the draft", []Ask{{"question", "See the draft", []string{}}}},
		{"ASK: See the draft", []Ask{{"question", "See the draft", []string{}}}},
		{"> ASK task: x", nil},
		{"- ASK task: x", nil},
		{"```\nASK task: x\n```", nil},
		{"`ASK task: x`", nil},
		{"ASK the owner: x", nil},
		{"Ask question: x", nil},
		{"All done. Want me to restore the rule?", nil},
		{"QUESTION: which one", nil},
		{"~~~\n```\nASK approval: Delete it?\n```\n~~~", nil},
		{"````\n```\nASK approval: Delete it?\n```\n````", nil},
		{"```foo```\nASK task: x", []Ask{{"task", "X", []string{"Done"}}}},
		{"```\ncode\n```\nASK task: x", []Ask{{"task", "X", []string{"Done"}}}},
		// The old marker, as the last line only.
		{"Built.\n\nNEED: a key", []Ask{{"question", "A key", []string{}}}},
		{"NEED: a key\n\nMore text.", nil},
		{"> NEED: a key", nil},
		{"```\nNEED: a key\n```", nil},
	} {
		if got := AsksIn(c.body); !reflect.DeepEqual(got, c.want) {
			t.Errorf("AsksIn(%q) = %+v, want %+v", c.body, got, c.want)
		}
	}
}

func TestOpenAsks(t *testing.T) {
	two := said("ASK task: Plug it in\nASK question: Which room?")
	plug, both := []string{"Plug it in"}, []string{"Plug it in", "Which room?"}
	for _, c := range []struct {
		name    string
		rows    []askRow
		parent  string
		working bool
		want    []string
	}{
		{"several in one message, work after them", []askRow{said("Halfway.\nASK task: Plug it in\nASK question: Which room?\n\nI'll go on."), said("Rest done.")}, "", false, both},
		{"an answer by name closes only its own", []askRow{two, told(`Re "Which room?": Porch`)}, "", false, plug},
		{"and the next reply keeps the other", []askRow{two, told(`Re "Which room?": Porch`), said("Porch it is.")}, "", false, plug},
		{"another message closes nothing yet", []askRow{two, told("Porch, thanks")}, "", true, both},
		{"nor does an unfinished reply", []askRow{two, told("Porch, thanks"), said("On it.")}, "", true, both},
		{"a finished reply keeps what it repeats", []askRow{two, told("Porch, thanks"), said("Done.\nASK task: Plug it in")}, "", false, plug},
		{"and closes the rest", []askRow{two, told("Porch, thanks"), said("Done.")}, "", false, []string{}},
		{"an automated message settles a finished reply", []askRow{two, told("Porch, thanks"), said("Done."), told("<task-notification>x"), said("Looking.")}, "", true, []string{}},
		{"two messages in a row wait for one reply", []askRow{said("ASK task: Plug it in"), told("Hi"), told("Also this")}, "", false, plug},
		{"automated messages close nothing", []askRow{said("ASK task: Plug it in"), told("[INBOX] 1 new"), said("Nothing for you."), told("<task-notification>done"), said("Built.")}, "", false, plug},
		{"a parent's answer by name closes it", []askRow{two, told("[agent-deck from:p1]\nRe \"Which room?\": Porch")}, "p1", false, plug},
		{"and one that Claude's own socket carried", []askRow{two, told("Another Claude session sent a message:\n[agent-deck from:p1]\nRe \"Which room?\": Porch\n\nThis came from another Claude session.")}, "p1", false, plug},
		{"a parent's message counts like the owner's", []askRow{two, told("[agent-deck from:p1]\nPorch"), said("Done.")}, "p1", false, []string{}},
		{"nor does one stored as a paste", []askRow{two, told("<pasted_content id=\"1\">\n[agent-deck from:p2]\nPorch\n</pasted_content>"), said("Done.")}, "", false, both},
		{"nor an automated one stored as a paste", []askRow{two, told("<pasted_content id=\"1\">\n[INBOX] 1 new\n</pasted_content>"), said("Done.")}, "", false, both},
		{"a parent's pasted answer closes it", []askRow{two, told("<pasted_content id=\"1\">\n[agent-deck from:p1]\nRe \"Which room?\": Porch\n</pasted_content>")}, "p1", false, plug},
		{"what the owner pastes is the owner's", []askRow{two, told("<pasted_content id=\"1\">\nPorch\n</pasted_content>"), said("Done.")}, "", false, []string{}},
		{"a send that names nobody closes nothing", []askRow{two, told("[agent-deck from:]\nPorch"), said("Done.")}, "", false, both},
		{"another session's message closes nothing", []askRow{two, told("[agent-deck from:p2]\nPorch"), said("Done.")}, "p1", false, both},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := openTexts(c.rows, c.parent, c.working); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("open = %q, want %q", got, c.want)
			}
		})
	}

	later := said("ASK task: Plug it in")
	later.At = later.At.AddDate(0, 0, 3)
	if got := openAsks([]askRow{said("ASK task: Plug it in"), told("Hi"), later}, "", false); len(got) != 1 || !got[0].At.Equal(said("").At) {
		t.Fatalf("a repeat must keep its age: %+v", got)
	}
}
