package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/asheshgoplani/agent-deck/internal/costs"
)

// forEachJSONLine streams non-empty lines from path using readTranscriptLine so
// corrupt or oversized lines are capped at maxTranscriptLineBytes instead of
// causing unbounded allocations.
func forEachJSONLine(path string, fn func(line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, transcriptReaderBufBytes)
	for {
		raw, _, tooLong, readErr := readTranscriptLine(r, maxTranscriptLineBytes)
		if !tooLong {
			if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
				fn(trimmed)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func finalizeHarnessAnalytics(analytics *SessionAnalytics, toolCounts map[string]int, firstTime, lastTime time.Time) {
	if len(toolCounts) > 0 {
		names := make([]string, 0, len(toolCounts))
		for name := range toolCounts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			analytics.ToolCalls = append(analytics.ToolCalls, ToolCall{
				Name:  name,
				Count: toolCounts[name],
			})
		}
	}

	analytics.StartTime = firstTime
	analytics.LastActive = lastTime
	if !firstTime.IsZero() && !lastTime.IsZero() {
		analytics.Duration = lastTime.Sub(firstTime)
	}
}

type agyStep struct {
	Type            string    `json:"type"`
	CreatedAt       time.Time `json:"created_at"`
	Model           string    `json:"model"`
	InputTokens     int       `json:"input_tokens"`
	CacheReadTokens int       `json:"cache_read_tokens"`
	OutputTokens    int       `json:"output_tokens"`
	ToolCalls       []struct {
		Name string `json:"name"`
	} `json:"tool_calls"`
}

// ParseAntigravityAnalytics parses an Antigravity CLI transcript.jsonl file
// into unified SessionAnalytics. Partial or malformed lines (such as a
// trailing line mid-write) are skipped quietly.
func ParseAntigravityAnalytics(path string) (*SessionAnalytics, error) {
	analytics := &SessionAnalytics{
		ToolCalls: []ToolCall{},
	}
	toolCounts := make(map[string]int)
	var firstTime, lastTime time.Time

	err := forEachJSONLine(path, func(line []byte) {
		if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) {
			return
		}
		var step agyStep
		if json.Unmarshal(line, &step) != nil || step.Type != "PLANNER_RESPONSE" {
			return
		}

		if !step.CreatedAt.IsZero() {
			if firstTime.IsZero() || step.CreatedAt.Before(firstTime) {
				firstTime = step.CreatedAt
			}
			if step.CreatedAt.After(lastTime) {
				lastTime = step.CreatedAt
			}
		}

		if step.Model != "" {
			analytics.Model = step.Model
			if _, effort := costs.SplitEffortSuffix(step.Model); effort != "" {
				analytics.Effort = effort
			}
		}

		analytics.InputTokens += step.InputTokens
		analytics.OutputTokens += step.OutputTokens
		analytics.CacheReadTokens += step.CacheReadTokens

		if prompt := step.InputTokens + step.CacheReadTokens; prompt > 0 {
			analytics.CurrentContextTokens = prompt
			if prompt > analytics.PeakContextTokens {
				analytics.PeakContextTokens = prompt
			}
		}

		analytics.TotalTurns++

		for _, tc := range step.ToolCalls {
			if tc.Name != "" {
				toolCounts[tc.Name]++
			}
		}
	})
	if err != nil {
		return nil, err
	}

	finalizeHarnessAnalytics(analytics, toolCounts, firstTime, lastTime)
	return analytics, nil
}

type codexAnalyticsRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type              string          `json:"type"`
		Model             string          `json:"model"`
		Effort            string          `json:"effort"`
		ReasoningEffort   string          `json:"reasoning_effort"`
		CollaborationMode json.RawMessage `json:"collaboration_mode"`
		Name              string          `json:"name"`
		Info              *struct {
			Total              *codexTokenUsage `json:"total_token_usage"`
			Last               *codexTokenUsage `json:"last_token_usage"`
			ModelContextWindow int              `json:"model_context_window"`
		} `json:"info"`
	} `json:"payload"`
}

type codexTokenUsage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	CacheWriteInputTokens int `json:"cache_write_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
}

// ParseCodexAnalytics parses a Codex rollout JSONL file into unified
// SessionAnalytics. Repeated token_count events with an unchanged running
// total are deduplicated so rate-limit refreshes do not double-count turns.
func ParseCodexAnalytics(path string) (*SessionAnalytics, error) {
	analytics := &SessionAnalytics{
		ToolCalls: []ToolCall{},
	}
	toolCounts := make(map[string]int)
	var (
		firstTime time.Time
		lastTime  time.Time
		lastTotal codexTokenUsage
	)

	err := forEachJSONLine(path, func(line []byte) {
		var rec codexAnalyticsRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		p := rec.Payload
		switch {
		case rec.Type == "session_meta":
			if p.Model != "" && analytics.Model == "" {
				analytics.Model = p.Model
			}
		case rec.Type == "turn_context":
			if p.Model != "" {
				analytics.Model = p.Model
			}
			if effort := codexTurnEffort(p.Effort, p.ReasoningEffort, p.CollaborationMode); effort != "" {
				analytics.Effort = effort
			}
		case rec.Type == "event_msg" && p.Type == "token_count":
			if p.Info == nil || p.Info.Total == nil || p.Info.Last == nil || *p.Info.Total == lastTotal {
				return
			}
			lastTotal = *p.Info.Total
			last := p.Info.Last

			in := max(last.InputTokens-last.CachedInputTokens, 0)
			analytics.InputTokens += in
			analytics.OutputTokens += last.OutputTokens
			analytics.CacheReadTokens += last.CachedInputTokens
			analytics.CacheWriteTokens += last.CacheWriteInputTokens

			if prompt := last.InputTokens + last.CacheWriteInputTokens; prompt > 0 {
				analytics.CurrentContextTokens = prompt
				if prompt > analytics.PeakContextTokens {
					analytics.PeakContextTokens = prompt
				}
			}

			if p.Info.ModelContextWindow > 0 {
				analytics.ReportedContextWindow = p.Info.ModelContextWindow
			}

			if !rec.Timestamp.IsZero() {
				if firstTime.IsZero() || rec.Timestamp.Before(firstTime) {
					firstTime = rec.Timestamp
				}
				if rec.Timestamp.After(lastTime) {
					lastTime = rec.Timestamp
				}
			}

			analytics.TotalTurns++
		case rec.Type == "response_item" && (p.Type == "function_call" || p.Type == "custom_tool_call" || p.Type == "local_shell_call"):
			name := p.Name
			if name == "" && p.Type == "local_shell_call" {
				name = "shell"
			}
			if name != "" {
				toolCounts[name]++
			}
		}
	})
	if err != nil {
		return nil, err
	}

	finalizeHarnessAnalytics(analytics, toolCounts, firstTime, lastTime)
	return analytics, nil
}

func codexTurnEffort(effort, reasoningEffort string, collaborationMode json.RawMessage) string {
	if s := strings.TrimSpace(effort); s != "" {
		return s
	}
	if s := strings.TrimSpace(reasoningEffort); s != "" {
		return s
	}
	if len(collaborationMode) == 0 {
		return ""
	}
	var mode struct {
		Settings struct {
			ReasoningEffort string `json:"reasoning_effort"`
		} `json:"settings"`
	}
	if json.Unmarshal(collaborationMode, &mode) == nil {
		return strings.TrimSpace(mode.Settings.ReasoningEffort)
	}
	return ""
}
