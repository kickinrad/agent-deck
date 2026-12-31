package session

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// StopReason says why a session is not working. "" means that it works.
type StopReason string

const (
	StopNone    StopReason = ""
	StopAsking  StopReason = "asking"  // an ASK line is open, even while it works on
	StopBlocked StopReason = "blocked" // a permission prompt or a menu is on its screen
	StopDone    StopReason = "done"    // its done line says ok
	StopFailed  StopReason = "failed"  // its done line says fail, or it is in error
	StopSilent  StopReason = "silent"  // the turn ended with none of these
)

// Stop is why a session stopped, in its own words. ReadStop finds it, the
// notify daemon stores it once per stop, and everything else reads the stored
// result: its flags, its messages to parents, needs-me and the web payload.
type Stop struct {
	Reason StopReason `json:"reason"`
	Asks   []Ask      `json:"asks"`
	Text   string     `json:"text"`
	At     time.Time  `json:"at"`

	// done is the done line, read before the words were cut to be stored.
	done *DoneSignal
	// refused: the turn ended with a refused prompt, which Text names.
	refused bool
}

// NeedsAnswer reports a session that somebody has to answer.
func (s *Stop) NeedsAnswer() bool {
	return s != nil && (s.Reason == StopAsking || s.Reason == StopBlocked || len(s.Asks) > 0)
}

// NeedsOwner reports a session the owner has to answer: it needs an answer
// and reports to no other session.
func (s *Stop) NeedsOwner(reportTarget string) bool {
	return strings.TrimSpace(reportTarget) == "" && s.NeedsAnswer()
}

// storedStop is one session's stop file, <data>/runtime/stops/<id>.json. Key
// is the evidence ReadStop read, so a daemon that restarts reads nothing twice.
type storedStop struct {
	Key  string `json:"key"`
	Stop Stop   `json:"stop"`
	// Told is the open asks the parent already has, by their words, and
	// ToldText the hash of the message it got with them.
	Told     []string `json:"told,omitempty"`
	ToldText string   `json:"told_text,omitempty"`
	// Done is Stop.done.
	Done *DoneSignal `json:"done,omitempty"`
}

func stopPath(id string) string {
	return filepath.Join(runtimeDirOrTemp("stops"), sanitizeInboxName(id)+".json")
}

type stopCacheEntry struct {
	size   int64
	mtime  time.Time
	stored storedStop
}

var (
	stopCacheMu sync.Mutex
	stopCache   = map[string]stopCacheEntry{}
)

// loadStoredStop reads one stop file. An unchanged file costs one stat, so a
// list or a menu poll may call it for every session.
func loadStoredStop(id string) (storedStop, bool) {
	path := stopPath(id)
	info, err := os.Stat(path)
	if err != nil {
		return storedStop{}, false
	}
	stopCacheMu.Lock()
	entry, ok := stopCache[path]
	stopCacheMu.Unlock()
	if ok && entry.size == info.Size() && entry.mtime.Equal(info.ModTime()) {
		return entry.stored, true
	}
	data, err := os.ReadFile(path) // #nosec G304 -- sanitized id under the data dir
	if err != nil {
		return storedStop{}, false
	}
	entry = stopCacheEntry{size: info.Size(), mtime: info.ModTime()}
	if err := json.Unmarshal(data, &entry.stored); err != nil {
		commsLog.Warn("stop_file_unreadable", slog.String("instance", id), slog.String("error", err.Error()))
		return storedStop{}, false
	}
	entry.stored.Stop.done = entry.stored.Done
	stopCacheMu.Lock()
	stopCache[path] = entry
	stopCacheMu.Unlock()
	return entry.stored, true
}

// LoadStop is the session's stored stop, nil while it works or when nothing
// was stored. It never reads a transcript or a pane.
func LoadStop(id string) *Stop {
	stored, ok := loadStoredStop(id)
	if !ok || stored.Stop.Reason == StopNone {
		return nil
	}
	stop := stored.Stop
	stop.Asks = slices.Clone(stop.Asks)
	return &stop
}

// StoreStop saves why a session stopped. key names the evidence it was read from.
func StoreStop(id, key string, stop Stop) error {
	return writeStoredStop(id, storedStop{Key: key, Stop: stop})
}

func writeStoredStop(id string, stored storedStop) error {
	if stored.Stop.Asks == nil {
		stored.Stop.Asks = []Ask{}
	}
	stored.Done = stored.Stop.done
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	path := stopPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileDurable(path, data, 0o600)
}

// RemoveStop deletes a session's stop file (session removal sweep).
func RemoveStop(id string) {
	path := stopPath(id)
	_ = os.Remove(path)
	stopCacheMu.Lock()
	delete(stopCache, path)
	stopCacheMu.Unlock()
}

// Signals that name a stop with no turn identity behind it: a prompt on the
// screen, an ask in the middle of a turn, or the last words of a CLI that names
// no turns. They carry the moment, so they never go stale.
const (
	blockedSignalPrefix = "blocked:"
	askSignalPrefix     = "ask:"
	wordsSignalPrefix   = "words:"
)

func isStopSignal(signal string) bool {
	return strings.HasPrefix(signal, blockedSignalPrefix) || strings.HasPrefix(signal, askSignalPrefix) || strings.HasPrefix(signal, wordsSignalPrefix)
}

func (s Stop) blockedSignal() string {
	return blockedSignalPrefix + turnTextHash(s.Text) + "@" + strconv.FormatInt(s.At.UnixNano(), 10)
}

func (s Stop) wordsSignal() string {
	if s.Text == "" {
		return ""
	}
	return wordsSignalPrefix + turnTextHash(s.Text) + "@" + strconv.FormatInt(s.At.UnixNano(), 10)
}

// reasonOfRecord names the stop of a record no ReadStop is behind: a one-shot
// worker's completion, a dead process, an older producer.
func reasonOfRecord(event TransitionNotificationEvent) StopReason {
	switch {
	case event.Kind == transitionKindFinished && event.DoneStatus == "ok":
		return StopDone
	case event.Kind == transitionKindFinished, event.ToStatus == string(StatusError):
		return StopFailed
	}
	return StopSilent
}

// stopHeadline is the words of a stop that needs an answer, for one line.
func stopHeadline(event TransitionNotificationEvent) string {
	if event.Reason == StopAsking && len(event.Asks) > 0 {
		words := make([]string, len(event.Asks))
		for i, ask := range event.Asks {
			words[i] = ask.Text
		}
		return strings.Join(words, " / ")
	}
	return strings.Join(strings.Fields(event.Text), " ")
}
