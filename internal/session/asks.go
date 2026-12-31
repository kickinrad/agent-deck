package session

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Asks: what a session wants from whoever it answers to. An agent writes
//
//	ASK question|approval|task: words [choice | choice]
//
// on a line of its own, outside quotes, lists and code blocks. The line
// counts wherever it stands in a message, in the middle of a turn too.

// Ask kinds. An unknown kind counts as a question, so no ask gets lost.
const (
	AskQuestion = "question"
	AskApproval = "approval"
	AskTask     = "task"
)

// Ask is one open ask.
type Ask struct {
	Kind    string   `json:"kind"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
}

// askDefaultOptions is what a kind offers when its line names no choices.
var askDefaultOptions = map[string][]string{
	AskQuestion: {},
	AskApproval: {"Yes", "No"},
	AskTask:     {"Done"},
}

const (
	maxAskOptions   = 9
	maxAskTextRunes = 500
)

var (
	askLeadMarks   = regexp.MustCompile(`^[*_]+|[*_]+$`)
	askMarkerMarks = regexp.MustCompile(`^([A-Z][A-Za-z -]*:)[*_]+`)
	askLink        = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	askEmphasis    = regexp.MustCompile("[*_`]{1,2}(\\S(?:.*?\\S)?)[*_`]{1,2}")
	askLine        = regexp.MustCompile(`^ASK(?: +([a-z-]+))?: *(\S.*)$`)
	askChoices     = regexp.MustCompile(`^(.*?)\s*\[([^\[\]]*\|[^\[\]]*)\]$`)
)

// ParseAskLine reads one line as an ask. A quote or a list item only talks
// about an ask, so those do not match; bold does.
func ParseAskLine(line string) (Ask, bool) {
	m := askLine.FindStringSubmatch(askPlain(line))
	if m == nil {
		return Ask{}, false
	}
	return newAsk(m[1], m[2])
}

func newAsk(kind, rest string) (Ask, bool) {
	if _, ok := askDefaultOptions[kind]; !ok {
		kind = AskQuestion
	}
	words, options := rest, []string{}
	if m := askChoices.FindStringSubmatch(rest); m != nil && m[1] != "" {
		for _, raw := range strings.Split(m[2], "|") {
			if o := askReadable(raw); o != "" && !slices.Contains(options, o) && len(options) < maxAskOptions {
				options = append(options, o)
			}
		}
		words = m[1]
	}
	if len(options) == 0 {
		options = askDefaultOptions[kind]
	}
	text := []rune(askReadable(words))
	if len(text) > maxAskTextRunes {
		text = text[:maxAskTextRunes]
	}
	if len(text) == 0 {
		return Ask{}, false
	}
	return Ask{Kind: kind, Text: askCapital(string(text)), Options: options}, true
}

// askPlain drops the bold an agent sometimes puts around the line or its marker.
func askPlain(line string) string {
	line = askLeadMarks.ReplaceAllString(line, "")
	return strings.TrimSpace(askMarkerMarks.ReplaceAllString(line, "$1"))
}

// askReadable turns links and emphasis into their words.
func askReadable(text string) string {
	return strings.TrimSpace(askEmphasis.ReplaceAllString(askLink.ReplaceAllString(text, "$1"), "$1"))
}

func askCapital(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(r)) + text[n:]
}

// AsksIn is the asks of one message, in order.
func AsksIn(body string) []Ask {
	var asks []Ask
	last, lastInCode := "", false
	eachLine(body, func(line string, code bool) {
		if strings.TrimSpace(line) != "" {
			last, lastInCode = line, code
		}
		if code {
			return
		}
		if ask, ok := ParseAskLine(line); ok {
			asks = append(asks, ask)
		}
	})
	// shortcut: the old marker still counts as a last line, until every rule
	// file teaches ASK.
	if rest, ok := strings.CutPrefix(askPlain(last), "NEED:"); ok && !lastInCode {
		if ask, ok := newAsk(AskQuestion, strings.TrimSpace(rest)); ok {
			asks = append(asks, ask)
		}
	}
	return asks
}

// AskAnswer starts a message that answers the ask with this text, so the
// agent and every reader know which ask it settles.
func AskAnswer(text string) string { return `Re "` + text + `":` }

// askRow is one message of a conversation, oldest first.
type askRow struct {
	User bool
	Body string
	At   time.Time
}

// automatedPrompts start the messages a timer, a tool or another agent put
// in the owner's place. They close no ask.
var automatedPrompts = []string{
	"[INBOX", "[ORDER ", "[SYSTEM NOTIFICATION", "[HEARTBEAT", "[Request interrupted",
	"<agent-message", "<task-notification>", "<system-reminder>", "<teammate-message", "<local-command", "<command-name>", "<command-message>",
	"Stop hook feedback:", "This session is being continued from a previous conversation",
	"Base directory for this skill:", "Caveat:",
}

// socketSendHeader is the line Claude puts above a message that came over its
// messaging socket (send_transport = "auto").
const socketSendHeader = "Another Claude session sent a message:\n"

// askReply is what a user row says to the session's asks: its words when the
// one the asks go to wrote it, else "". That is the owner, or the session it
// reports to (reportsTo), whose messages carry a send envelope.
func askReply(row askRow, reportsTo string) string {
	text, ok := unwrapLeadingPastedContent(row.Body)
	if !ok {
		text = strings.TrimSpace(row.Body)
	}
	text, bySocket := strings.CutPrefix(text, socketSendHeader)
	text = strings.TrimSpace(text)
	if isSend, from := parseSendEnvelope(text); isSend {
		if from == "" || from != reportsTo {
			return ""
		}
		_, words, _ := strings.Cut(text, "]")
		return strings.TrimSpace(words)
	}
	if bySocket {
		return "" // it names no sender
	}
	for _, start := range automatedPrompts {
		if strings.HasPrefix(text, start) {
			return ""
		}
	}
	return text
}

type openAsk struct {
	Ask
	At       time.Time
	doubtful bool
}

// openAsks is the asks still open, oldest first, with the time each was first
// asked. An ask closes when it is answered by name. After any other message
// from the one it goes to, the session's next full reply repeats what is
// still open and the rest closes. working says that reply is not finished yet.
func openAsks(rows []askRow, reportsTo string, working bool) []openAsk {
	var open []openAsk
	replied := false
	settle := func() {
		if replied {
			open = slices.DeleteFunc(open, func(a openAsk) bool { return a.doubtful })
		}
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, row := range rows {
		if strings.TrimSpace(row.Body) == "" {
			continue
		}
		if !row.User {
			replied = true
			for _, ask := range AsksIn(row.Body) {
				i := slices.IndexFunc(open, func(a openAsk) bool { return a.Text == ask.Text })
				if i < 0 {
					open = append(open, openAsk{Ask: ask, At: row.At})
					continue
				}
				open[i].Ask, open[i].doubtful = ask, false
			}
			continue
		}
		reply := flat(askReply(row, reportsTo))
		if reply == "" {
			settle()
			continue
		}
		if i := slices.IndexFunc(open, func(a openAsk) bool { return strings.HasPrefix(reply, flat(AskAnswer(a.Text))) }); i >= 0 {
			open = slices.Delete(open, i, i+1)
			continue
		}
		settle()
		for i := range open {
			open[i].doubtful = true
		}
		replied = false
	}
	if !working {
		settle()
	}
	return open
}

// line is the ask as an agent writes it.
func (a Ask) line() string {
	out := "ASK " + a.Kind + ": " + a.Text
	if len(a.Options) > 0 {
		out += " [" + strings.Join(a.Options, " | ") + "]"
	}
	return out
}
