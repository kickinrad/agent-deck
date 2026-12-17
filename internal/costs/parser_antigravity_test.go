package costs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An agy step log: each PLANNER_RESPONSE step carries its own usage.
const antigravityStepLog = `{"step_index":0,"type":"USER_INPUT","content":"hi"}
{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-high","input_tokens":1200,"cache_read_tokens":800,"output_tokens":300}
{"step_index":2,"type":"GENERIC","content":"ok"}
not json
{"step_index":3,"type":"PLANNER_RESPONSE","model":"gemini-4-neon","input_tokens":50,"cache_read_tokens":0,"output_tokens":10}
{"step_index":4,"type":"PLANNER_RESPONSE","model":"gemini-4-neon","input_tokens":0,"cache_read_tokens":0,"output_tokens":0}
`

func TestAntigravityTranscriptParser(t *testing.T) {
	parser := &AntigravityTranscriptParser{}
	assert.True(t, parser.CanParse("antigravity"))
	assert.False(t, parser.CanParse("gemini"))

	events, err := parser.Parse(antigravityStepLog)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, CostEvent{Model: "gemini-4-hydrogen", InputTokens: 1200, CacheReadTokens: 800, OutputTokens: 300}, events[0])
	assert.Equal(t, CostEvent{Model: "gemini-4-neon", InputTokens: 50, OutputTokens: 10}, events[1])
}

func TestCollectorPricesAntigravitySteps(t *testing.T) {
	c := NewCollector(NewPricer(PricerConfig{}))
	events, err := c.Collect("antigravity", "agy-1", antigravityStepLog)
	require.NoError(t, err)
	require.Len(t, events, 2)
	// gemini-4-hydrogen: $1.50 in, $7.50 out, $0.075 cache read per 1M tokens.
	assert.Equal(t, int64(1800+2250+60), events[0].CostMicrodollars)
	assert.Equal(t, "agy-1", events[0].SessionID)
}
