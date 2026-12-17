package query

import (
	"encoding/json"
	"fmt"
	"strings"
)

// antigravityStep maps one line of an Antigravity CLI (agy) step log,
// brain/<conversation>/.system_generated/logs/transcript.jsonl, onto row
// frames. Each line is one step, written once, keyed by step_index, so row
// ids are step:<step_index> (with a suffix for a step's extra parts) and
// survive tail windows and reconnects. A step without an index has no
// stable id and is skipped.
func antigravityStep(rec map[string]json.RawMessage, raw []byte) []RowFrame {
	idx, ok := jsonInt(rec["step_index"])
	if !ok {
		return nil
	}
	typ, ts := timelineString(rec["type"]), timelineString(rec["created_at"])
	id := fmt.Sprintf("step:%d", idx)
	switch typ {
	case "USER_INPUT":
		text := timelineString(rec["content"])
		if inner := xmlTag(text, "USER_REQUEST"); inner != "" {
			text = inner
		}
		return []RowFrame{rowFrame(Row{ID: id, Kind: "user", TS: ts, Body: text, RawType: typ})}
	case "PLANNER_RESPONSE":
		return antigravityPlannerResponse(rec, id, ts)
	case "GENERIC":
		return []RowFrame{rowFrame(antigravityToolResult(rec, id, ts))}
	case "CHECKPOINT":
		return []RowFrame{rowFrame(Row{ID: id, Kind: "compaction", TS: ts, Title: "Context compacted", Body: timelineString(rec["content"]), RawType: typ})}
	case "ERROR_MESSAGE":
		text := firstNonEmptyString(timelineString(rec["error"]), timelineString(rec["content"]))
		return []RowFrame{rowFrame(Row{ID: id, Kind: "system", TS: ts, Title: firstLine(text, 120), Body: text, IsError: boolPtr(true), RawType: typ})}
	case "SYSTEM_MESSAGE":
		// Harness reminders injected into the model's context, not the
		// conversation.
		return nil
	}
	return []RowFrame{rowFrame(otherRow(id, ts, typ, raw))}
}

// antigravityPlannerResponse splits a model step into its thinking, its
// reply text and one tool row per call, in that order.
func antigravityPlannerResponse(rec map[string]json.RawMessage, id, ts string) []RowFrame {
	const typ = "PLANNER_RESPONSE"
	var out []RowFrame
	if thinking := timelineString(rec["thinking"]); strings.TrimSpace(thinking) != "" {
		out = append(out, rowFrame(Row{ID: id + "#thinking", Kind: "thinking", TS: ts, Title: "Thinking", Body: thinking, RawType: typ}))
	}
	if text := timelineString(rec["content"]); strings.TrimSpace(text) != "" {
		out = append(out, rowFrame(Row{ID: id, Kind: "assistant", TS: ts, Body: text, RawType: typ}))
	}
	for n, call := range timelineArray(rec["tool_calls"]) {
		c := timelineObject(call)
		name := timelineString(c["name"])
		args := timelineObject(c["args"])
		arg := func(key string) string { return antigravityArg(args[key]) }
		detail := firstNonEmptyString(arg("CommandLine"), arg("Path"), arg("Prompt"))
		title := firstNonEmptyString(arg("toolSummary"), name+" "+firstLine(detail, 120))
		out = append(out, rowFrame(Row{
			ID: fmt.Sprintf("%s#call:%d", id, n), Kind: "tool", TS: ts, Title: firstLine(title, 160), Detail: detail, RawType: typ,
			Meta: map[string]any{"tool_name": name, "input": rawJSONValue(c["args"])},
		}))
	}
	return out
}

// antigravityArg reads one tool argument. agy stores each value as JSON
// text inside a string ("\"ls -la\""), so a value that decodes to a string
// is unwrapped once.
func antigravityArg(raw json.RawMessage) string {
	s := timelineString(raw)
	var inner string
	if json.Unmarshal([]byte(s), &inner) == nil {
		return inner
	}
	return s
}

// antigravityToolResult is a GENERIC step: one tool's output. agy heads the
// output with Created At / Completed At lines, which the row drops.
func antigravityToolResult(rec map[string]json.RawMessage, id, ts string) Row {
	status := timelineString(rec["status"])
	text := antigravityStripStepHeader(timelineString(rec["content"]))
	errText := timelineString(rec["error"])
	if strings.TrimSpace(text) == "" {
		text = errText
	}
	failed := errText != "" || status == "ERROR" || status == "CANCELED" || status == "INVALID"
	row := resultRow(id, text, failed)
	row.Kind, row.TS, row.RawType = "tool", ts, "GENERIC"
	row.Title = firstLine(text, 120)
	if status == "RUNNING" {
		row.Finished = boolPtr(false)
	}
	if status != "" {
		row.Meta["status"] = status
	}
	return row
}

func antigravityStripStepHeader(text string) string {
	lines := strings.Split(text, "\n")
	for len(lines) > 0 {
		l := strings.TrimSpace(lines[0])
		if l != "" && !strings.HasPrefix(l, "Created At:") && !strings.HasPrefix(l, "Completed At:") {
			break
		}
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}
