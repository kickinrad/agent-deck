package costs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/recall/reader"
)

// Transcript tools: the native transcripts ScanTranscriptUsage reads.
const (
	ToolClaude      = "claude"
	ToolCodex       = "codex"
	ToolAntigravity = "antigravity"
)

// transcriptScanners reads the usage records of one transcript, per tool.
// Every record carries a UUID that is stable across re-reads of the same
// append-only file, so the importer's dedup makes a re-scan free.
var transcriptScanners = map[string]func(path string) ([]reader.Usage, error){
	ToolClaude: func(path string) ([]reader.Usage, error) {
		return reader.ScanClaudeUsage(context.Background(), path)
	},
	ToolCodex:       ScanCodexUsage,
	ToolAntigravity: ScanAntigravityUsage,
}

// ScanTranscriptUsage reads the usage records of tool's transcript at path.
func ScanTranscriptUsage(tool, path string) ([]reader.Usage, error) {
	scan, ok := transcriptScanners[tool]
	if !ok {
		return nil, fmt.Errorf("no usage scanner for tool %q", tool)
	}
	return scan(path)
}

// forEachJSONLine calls fn with every line of the file at path. Lines have
// no length cap: Codex session_meta lines embed full instructions.
func forEachJSONLine(path string, fn func(line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			fn(line)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// antigravityStep is one line of an Antigravity CLI (agy) step log,
// brain/<conversation>/.system_generated/logs/transcript.jsonl. Every
// PLANNER_RESPONSE step records the model and the tokens of that one call.
type antigravityStep struct {
	StepIndex       *int64    `json:"step_index"`
	Type            string    `json:"type"`
	CreatedAt       time.Time `json:"created_at"`
	Model           string    `json:"model"`
	InputTokens     int64     `json:"input_tokens"`
	CacheReadTokens int64     `json:"cache_read_tokens"`
	OutputTokens    int64     `json:"output_tokens"`
}

// antigravityEffortSuffixes are the effort levels agy appends to a model ID
// (gemini-4-hydrogen-high); the price and context window belong to the base model.
var antigravityEffortSuffixes = []string{"-none", "-low", "-medium", "-high", "-xhigh", "-max"}

// SplitEffortSuffix splits a trailing Antigravity reasoning-effort suffix
// (case-insensitively) from a model ID, returning the base model and lowercase
// effort level. When no known effort suffix is present, effort is "".
func SplitEffortSuffix(model string) (base, effort string) {
	lower := strings.ToLower(model)
	for _, suffix := range antigravityEffortSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return model[:len(model)-len(suffix)], suffix[1:]
		}
	}
	return model, ""
}

// StripEffortSuffix removes a trailing Antigravity reasoning-effort suffix
// (case-insensitively) so callers resolve pricing and context windows on the
// base model ID.
func StripEffortSuffix(model string) string {
	base, _ := SplitEffortSuffix(model)
	return base
}

// ScanAntigravityUsage returns one usage record per PLANNER_RESPONSE step
// of an agy step log, keyed agy:<conversation>:step:<step_index>. The
// conversation is the brain/<id> directory the log lives under. A line that
// is not JSON (agy mid-write on the last line) is skipped.
func ScanAntigravityUsage(path string) ([]reader.Usage, error) {
	conversation := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	var out []reader.Usage
	err := forEachJSONLine(path, func(line []byte) {
		if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) {
			return
		}
		var step antigravityStep
		if json.Unmarshal(line, &step) != nil || step.Type != "PLANNER_RESPONSE" || step.StepIndex == nil {
			return
		}
		out = append(out, reader.Usage{
			UUID:   "agy:" + conversation + ":step:" + strconv.FormatInt(*step.StepIndex, 10),
			TS:     step.CreatedAt,
			Model:  StripEffortSuffix(step.Model),
			In:     step.InputTokens,
			Out:    step.OutputTokens,
			CacheR: step.CacheReadTokens,
		})
	})
	return out, err
}

// codexRolloutLine is one line of a Codex rollout JSONL.
type codexRolloutLine struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type  string `json:"type"`
		ID    string `json:"id"`
		Model string `json:"model"`
		Info  *struct {
			Total *codexTokenUsage `json:"total_token_usage"`
			Last  *codexTokenUsage `json:"last_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

type codexTokenUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
}

// ScanCodexUsage returns one usage record per model call in a Codex rollout:
// every event_msg token_count whose running total moved, priced from its
// last_token_usage under the model of the latest turn_context (session_meta's
// before the first turn). Records are keyed codex:<session>:ord:<n>, n
// counting those calls from 1; the session is session_meta's id. Codex
// counts cached input inside input_tokens, so it is split out here.
func ScanCodexUsage(path string) ([]reader.Usage, error) {
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	var (
		out       []reader.Usage
		model     string
		lastTotal codexTokenUsage
		ordinal   int
	)
	err := forEachJSONLine(path, func(line []byte) {
		var rec codexRolloutLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		p := rec.Payload
		switch {
		case rec.Type == "session_meta":
			if p.ID != "" {
				session = p.ID
			}
			if p.Model != "" && model == "" {
				model = p.Model
			}
		case rec.Type == "turn_context":
			if p.Model != "" {
				model = p.Model
			}
		case rec.Type == "event_msg" && p.Type == "token_count":
			// Codex repeats token_count with an unchanged total (rate-limit
			// refreshes); only a moved total is a new model call.
			if p.Info == nil || p.Info.Total == nil || p.Info.Last == nil || *p.Info.Total == lastTotal {
				return
			}
			lastTotal = *p.Info.Total
			ordinal++
			last := p.Info.Last
			out = append(out, reader.Usage{
				UUID:   "codex:" + session + ":ord:" + strconv.Itoa(ordinal),
				TS:     rec.Timestamp,
				Model:  model,
				In:     max(last.InputTokens-last.CachedInputTokens, 0),
				Out:    last.OutputTokens,
				CacheR: last.CachedInputTokens,
				CacheW: last.CacheWriteInputTokens,
			})
		}
	})
	return out, err
}

// LiveUsageSync imports the new usage of live sessions' transcripts. It
// re-reads a transcript only when its size changed since the last sync, so
// calling it on every status transition costs one stat when nothing is new.
// Safe for concurrent use.
type LiveUsageSync struct {
	mu       sync.Mutex
	importer *UsageImporter
	sizes    map[string]int64 // path -> size at the last sync
}

// NewLiveUsageSync returns a LiveUsageSync writing to store.
func NewLiveUsageSync(store *Store, pricer *Pricer) *LiveUsageSync {
	return &LiveUsageSync{importer: NewUsageImporter(store, pricer), sizes: map[string]int64{}}
}

// Sync imports the usage in tool's transcript at path that instanceID has
// not recorded yet, and returns how many events it imported.
func (l *LiveUsageSync) Sync(instanceID, tool, path string) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("stat transcript %s: %w", path, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if size, ok := l.sizes[path]; ok && size == info.Size() {
		return 0, nil
	}
	events, err := ScanTranscriptUsage(tool, path)
	if err != nil {
		return 0, fmt.Errorf("scan %s: %w", path, err)
	}
	imported, _, errs := l.importer.Import(instanceID, events)
	if len(errs) > 0 {
		return imported, errors.New(strings.Join(errs, "; "))
	}
	l.sizes[path] = info.Size()
	return imported, nil
}
