package costs

import (
	"encoding/json"
	"strings"
)

// AntigravityTranscriptParser reads usage from an Antigravity CLI (agy) step
// log, brain/<conversation>/.system_generated/logs/transcript.jsonl. Every
// PLANNER_RESPONSE step records the model and the tokens of that one model
// call, so each becomes one cost event.
type AntigravityTranscriptParser struct {
	pricer *Pricer
}

type antigravityPlannerStep struct {
	Type            string `json:"type"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"input_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
}

// antigravityEffortSuffixes are the effort levels agy appends to a model ID
// (gemini-4-hydrogen-high); the price belongs to the base model.
var antigravityEffortSuffixes = []string{"-none", "-low", "-medium", "-high", "-xhigh", "-max"}

func (p *AntigravityTranscriptParser) Name() string { return "antigravity" }

func (p *AntigravityTranscriptParser) CanParse(toolType string) bool {
	return toolType == "antigravity"
}

// Parse returns one event per PLANNER_RESPONSE step with usage. A line that
// is not JSON (agy mid-write on the last line) is skipped, not an error.
func (p *AntigravityTranscriptParser) Parse(input string) ([]CostEvent, error) {
	var events []CostEvent
	for _, line := range strings.Split(input, "\n") {
		if !strings.Contains(line, `"PLANNER_RESPONSE"`) {
			continue
		}
		var step antigravityPlannerStep
		if json.Unmarshal([]byte(line), &step) != nil || step.Type != "PLANNER_RESPONSE" {
			continue
		}
		if step.InputTokens == 0 && step.OutputTokens == 0 && step.CacheReadTokens == 0 {
			continue
		}
		events = append(events, CostEvent{
			Model:           antigravityBaseModel(step.Model),
			InputTokens:     step.InputTokens,
			CacheReadTokens: step.CacheReadTokens,
			OutputTokens:    step.OutputTokens,
		})
	}
	return events, nil
}

func antigravityBaseModel(model string) string {
	for _, suffix := range antigravityEffortSuffixes {
		if base, ok := strings.CutSuffix(model, suffix); ok {
			return base
		}
	}
	return model
}
