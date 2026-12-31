package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/recall/query"
	"github.com/asheshgoplani/agent-deck/internal/send"
	"github.com/asheshgoplani/agent-deck/internal/tmux"
)

const (
	// stopTailRows and stopTailBytes bound how far back an open ask is looked for.
	stopTailRows  = 120
	stopTailBytes = 4 << 20
	// quietTurn is how long a turn that has not ended may write
	// nothing before the pane decides whether it still works. Until then the
	// rollout is trusted over a pane that was read as idle or in error.
	quietTurn      = time.Minute
	maxPromptRunes = 1000
)

// stopEvidence is what the caller already knows about the session's state.
type stopEvidence struct {
	status string
	hook   *HookStatus
	now    time.Time
}

// ReadStop finds why a session is not working and what it said. It reads the
// end of the transcript, and the pane of a session that waits: the notify
// daemon calls it once per stop and stores the result (LoadStop). A list or a
// menu poll never calls it.
func ReadStop(inst *Instance, peers []*Instance) Stop {
	if inst == nil {
		return Stop{}
	}
	stop, _ := readStop(inst, peers, stopEvidence{
		status: string(inst.GetStatusThreadSafe()), hook: readHookStatusFile(inst.ID), now: time.Now(),
	})
	return stop
}

// readStop is ReadStop on the caller's evidence. settled is false while the
// evidence is still arriving (a reply not written yet, a dialog not drawn, a
// turn that has not ended): ask again soon and store nothing as final.
func readStop(inst *Instance, peers []*Instance, ev stopEvidence) (stop Stop, settled bool) {
	status := normalizeStatusString(ev.status)
	atRest := isRecordableTurnStatus(status)
	if !atRest && status != string(StatusRunning) {
		return Stop{}, true // starting, queued, stopped: nothing it said is open
	}
	words := readStopWords(inst, peers)
	text, settled := "", true
	if atRest {
		if prompt, open, sure := blockedOn(inst, ev); open {
			at := ev.now
			if hookBlocks(ev.hook) {
				at = hookReceivedAt(ev.hook)
			}
			return Stop{Reason: StopBlocked, Asks: words.asks(inst, true), Text: prompt, At: at}, true
		} else if !sure {
			settled = false
		}
		if words.pending || turnStillOpen(inst, words, ev.now) {
			atRest, settled = false, false
		}
		text = words.text
	}
	open := openAsks(words.rows, inst.ReportTargetID(), !atRest)
	asks := make([]Ask, 0, len(open))
	for _, a := range open {
		asks = append(asks, a.Ask)
	}
	stop = Stop{Asks: asks, Text: text, At: words.at}
	if atRest && words.hasDone {
		stop.done = &words.done
	}
	stop.refused = atRest && words.refusal != ""
	switch {
	case atRest && words.hasDone && words.done.Status == "ok":
		stop.Reason = StopDone // an older ask that is still open goes with it
	case atRest && words.hasDone:
		stop.Reason = StopFailed
	case len(open) > 0:
		stop.Reason, stop.At = StopAsking, open[0].At
		if text == "" {
			stop.Text = words.text
		}
	case !atRest:
		return Stop{}, settled
	case status == string(StatusError):
		stop.Reason = StopFailed
		if text == "" {
			stop.Text = paneErrorText(string(turnCachedSubstate(inst)))
		}
	case len(words.rows) == 0 && words.readable:
		return Stop{}, settled // at its first prompt: nothing was asked of it yet
	default:
		stop.Reason = StopSilent
	}
	if stop.At.IsZero() {
		stop.At = ev.now
	}
	return stop, settled
}

// stopWords is what the end of a transcript says.
type stopWords struct {
	path     string
	readable bool // this harness has a transcript we read; it may be empty
	pending  bool // the reply to the last prompt is not written yet
	rows     []askRow
	text     string // the last reply after the last prompt
	at       time.Time
	done     DoneSignal
	hasDone  bool
	refusal  string    // the prompt whose refusal ended the turn
	agyOpen  bool      // agy: its log ends inside a turn
	endAt    time.Time // of the last row
}

func (w stopWords) asks(inst *Instance, working bool) []Ask {
	out := []Ask{}
	for _, a := range openAsks(w.rows, inst.ReportTargetID(), working) {
		out = append(out, a.Ask)
	}
	return out
}

func readStopWords(inst *Instance, peers []*Instance) (w stopWords) {
	src, _, err := LiveRowsSource(inst, peers)
	if err != nil {
		w.readable = errors.Is(err, ErrNoNativeTranscript)
		return w
	}
	w.readable, w.path = true, src.Path
	tl, err := query.ReadRows(context.Background(), src, query.RowsOptions{
		Tail: stopTailRows, MaxBytes: stopTailBytes, Kinds: []string{"user", "assistant", "system"}, SkipEmptyBody: true,
	})
	if err != nil {
		commsLog.Warn("stop_rows_unreadable", slog.String("instance", inst.ID), slog.String("error", err.Error()))
	}
	for i := range tl.Turns {
		row := &tl.Turns[i]
		if row.Kind == "system" && !row.FromPeer() {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, row.TS)
		w.rows = append(w.rows, askRow{User: row.Kind != "assistant", Body: row.Body, At: at})
	}
	w.readEnd(src)
	if w.refusal != "" {
		// Claude writes the refusal as a prompt of the user's.
		for n := len(w.rows); n > 0 && strings.HasPrefix(w.rows[n-1].Body, "[Request interrupted"); n-- {
			w.rows = w.rows[:n-1]
		}
		w.lastReply()
		w.text = strings.TrimSpace(w.refusal + "\n\n" + w.text) // first, for the wake line
		w.at = w.endAt
		w.agyOpen = w.agyOpen && !w.hasDone
		return w
	}
	if IsClaudeCompatible(inst.Tool) {
		// The turn classifier tells a prompt from a tool result, a
		// compaction and a reply that is not written yet.
		facts, err := turnFacts.Facts(src.Path)
		if err != nil || facts.Compaction {
			w.lastReply()
			return w
		}
		w.pending, w.text, w.at = facts.Pending, facts.Text, facts.At
		w.done, w.hasDone = facts.Done, facts.HasDone
		return w
	}
	w.lastReply()
	return w
}

// lastReply takes the last assistant row after the last user row.
func (w *stopWords) lastReply() {
	if n := len(w.rows); n > 0 && !w.rows[n-1].User {
		w.text, w.at = strings.TrimSpace(w.rows[n-1].Body), w.rows[n-1].At
		w.done, w.hasDone = ScanDoneSentinel(w.text)
	}
}

var agyDenial = regexp.MustCompile(`user denied permission (?:for |to run command:\s*)([^\n]+)`)

// readEnd reads the last rows of every kind, for how the turn ended.
func (w *stopWords) readEnd(src query.RowsSource) {
	tl, err := query.ReadRows(context.Background(), src, query.RowsOptions{Tail: 20, MaxBytes: 1 << 20})
	if err != nil || len(tl.Turns) == 0 {
		return
	}
	rows, interrupted := tl.Turns, false
	for n := len(rows); n > 0; n-- {
		row := rows[n-1]
		if row.Kind == "other" {
			continue // the CLI's own bookkeeping, written after the turn too
		}
		if row.Kind == "turn_end" || (row.Kind == "user" && strings.HasPrefix(strings.TrimSpace(row.Body), "[Request interrupted")) {
			interrupted = interrupted || row.Kind == "user" || row.Meta["status"] == "interrupted"
			continue
		}
		if src.Harness == "antigravity" {
			w.agyOpen = row.Kind != "assistant" && row.Kind != "system" && row.Kind != "compaction"
		}
		failed, finished := row.IsError != nil && *row.IsError, row.Finished == nil || *row.Finished
		name, _ := row.Meta["tool_name"].(string)
		what := strings.TrimSpace(name + " `" + strings.Join(strings.Fields(row.Detail), " ") + "`")
		switch {
		case failed && strings.Contains(row.Body, "doesn't want to proceed with this tool use"):
			w.refusal = "A prompt was refused: " + what
		case failed && agyDenial.MatchString(row.Body):
			w.refusal = "A prompt was refused: " + strings.TrimSpace(agyDenial.FindStringSubmatch(row.Body)[1])
		case row.Meta["status"] == "CANCELED" && src.Harness == "antigravity":
			// agy names the command in the call, one row up.
			w.refusal = "Interrupted before it finished"
			if n > 1 && rows[n-2].Detail != "" {
				w.refusal += ": `" + strings.Join(strings.Fields(rows[n-2].Detail), " ") + "`"
			}
		case src.Harness == "codex" && interrupted && !finished && row.Detail != "":
			// Codex writes one event for a refused prompt and for Escape.
			w.refusal = "Interrupted before it finished: `" + strings.Join(strings.Fields(row.Detail), " ") + "`"
		}
		w.endAt, _ = time.Parse(time.RFC3339Nano, row.TS)
		return
	}
}

// turnStillOpen reports a turn that began and has not ended in the session's
// own log. It overrules a status read from the pane, which has called a
// working child idle, then in error.
func turnStillOpen(inst *Instance, w stopWords, now time.Time) bool {
	switch {
	case IsAntigravityCompatible(inst.Tool):
		// agy may go on after a refusal; its screen says so at once.
		quiet := quietTurn
		if w.refusal != "" {
			quiet = 0
		}
		return w.agyOpen && paneMayWork(inst, w.path, now, quiet, func(raw string) bool {
			return !tmux.NewPromptDetector("antigravity").HasPrompt(tmux.StripANSI(raw))
		})
	case IsCodexCompatible(inst.Tool):
		return w.path != "" && codexTurnOpen(w.path) && paneMayWork(inst, w.path, now, quietTurn, func(raw string) bool {
			return !codexContentAtComposer(inst.Tool, tmux.StripANSI(raw)) && !PaneMenuOpen(inst.Tool, raw)
		})
	}
	return false
}

// paneMayWork decides whether an open turn still runs: while its log is younger
// than quiet, or until the pane shows that it does not.
func paneMayWork(inst *Instance, path string, now time.Time, quiet time.Duration, working func(raw string) bool) bool {
	if stopPaneDead(inst) {
		return false
	}
	if info, err := os.Stat(path); err == nil && now.Sub(info.ModTime()) < quiet {
		return true
	}
	raw, ok := stopPane(inst)
	return !ok || working(raw)
}

func codexTurnOpen(path string) bool {
	open := false
	_, err := scanCodexRolloutBackwardBounded(path, codexTurnEndInitialScanBytes, codexTurnEndMaxScanBytes, func() func(codexRolloutRecord) bool {
		open = false
		return func(record codexRolloutRecord) bool {
			if record.Type != "event_msg" {
				return false
			}
			switch record.Payload.Type {
			case "task_started", "turn_started":
				open = true
				return true
			case "task_complete", "turn_complete", "turn_aborted":
				return true
			}
			return false
		}
	})
	return err == nil && open
}

// stopPane and stopPaneDead read the session's pane; tests replace them. An
// instance a slow status probe still holds is not read: waiting for its lock
// would stall the daemon's one loop.
var (
	stopPane = func(inst *Instance) (string, bool) {
		if instanceBusy(inst) {
			return "", false
		}
		ts := inst.GetTmuxSession()
		if ts == nil {
			return "", false
		}
		raw, err := ts.CapturePane()
		return raw, err == nil
	}
	stopPaneDead = func(inst *Instance) bool {
		ts := inst.GetTmuxSession()
		return ts == nil || !inst.Exists() || ts.IsPaneDead()
	}
)

func hookBlocks(hs *HookStatus) bool {
	return hs != nil && hookEventBlocksTurn(hs.Event) && normalizeStatusString(hs.Status) == string(StatusWaiting)
}

func hookReceivedAt(hs *HookStatus) time.Time {
	if !hs.ReceivedAt.IsZero() {
		return hs.ReceivedAt
	}
	return hs.UpdatedAt
}

// blockedOn finds the permission prompt or menu a session sits at, and its
// words. The hook fires before the dialog is drawn and its own answer can
// close it, so the pane confirms it. sure is false in between.
func blockedOn(inst *Instance, ev stopEvidence) (prompt string, open, sure bool) {
	byHook := hookBlocks(ev.hook)
	if byHook {
		prompt = ev.hook.PermissionPrompt
	}
	raw, ok := stopPane(inst)
	if !ok {
		return prompt, byHook, true
	}
	if !PaneMenuOpen(inst.Tool, raw) {
		if !byHook {
			return "", false, true
		}
		if ev.now.Sub(hookReceivedAt(ev.hook)) < blockingHookGrace {
			return "", false, false
		}
		// The dialog closed, or it is one no detector knows.
		switch tmux.NewPromptDetector(PromptDetectorTool(inst.Tool)).ClassifySubstate(tmux.StripANSI(raw)) {
		case tmux.SubstateIdleAtEmptyPrompt, tmux.SubstateRunning:
			return "", false, true
		}
		return prompt, true, true
	}
	if prompt == "" {
		prompt = panePrompt(raw)
	}
	return prompt, true, true
}

var (
	firstOptionRow = regexp.MustCompile(`^(?:[❯›>→]\s*)?1[.)]\s+\S`)
	transcriptRow  = regexp.MustCompile(`^(?:[•●○⏺]|[❯›>]\s)`)
)

// panePrompt is the text above the options of the dialog drawn on raw: what
// is asked, with the command or file it is about.
func panePrompt(raw string) string {
	lines := strings.Split(tmux.StripANSI(raw), "\n")
	first := -1
	for i := range lines {
		if firstOptionRow.MatchString(dialogLine(lines[i])) {
			first = i
		}
	}
	if first < 0 {
		return ""
	}
	var words []string
	for i := first - 1; i >= 0 && first-i <= 3*waitQuestionLookback; i-- {
		line := dialogLine(lines[i])
		if send.IsComposerBorderLine(lines[i]) || transcriptRow.MatchString(line) {
			break
		}
		if line != "" {
			words = append([]string{line}, words...)
		}
	}
	text := []rune(strings.Join(words, "\n"))
	if len(text) > maxPromptRunes {
		text = append(text[:maxPromptRunes], '…')
	}
	return string(text)
}

func dialogLine(line string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(line), settleBoxChars))
}

// stopKey names the evidence a stop is read from: while it stays the same,
// so does the stop. size is the transcript's.
func stopKey(inst *Instance, path string, ev stopEvidence) (key string, size int64) {
	key = normalizeStatusString(ev.status) + "|" + string(turnCachedSubstate(inst)) + "|" + inst.ReportTargetID()
	if hookBlocks(ev.hook) {
		key += fmt.Sprintf("|%s@%d", ev.hook.Event, hookReceivedAt(ev.hook).UnixNano())
	}
	if path == "" {
		return key, 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return key, 0
	}
	return key + fmt.Sprintf("|%s|%d|%d", path, info.Size(), info.ModTime().UnixNano()), info.Size()
}
