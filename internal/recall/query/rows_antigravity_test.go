package query

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// antigravityTranscript is an agy step log in the shape agy writes: one step
// per line, keyed by step_index.
const antigravityTranscript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-02T04:16:09Z","content":"<USER_REQUEST>\nList the repo\n</USER_REQUEST>"}
{"step_index":1,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-02T04:16:09Z","content":"The following is a <SYSTEM_MESSAGE> not actually sent by the user."}
{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-02T04:16:10Z","model":"gemini-4-hydrogen-high","input_tokens":10,"cache_read_tokens":0,"output_tokens":5,"thinking":"Look at the tree first.","content":"Listing it.","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls -la\"","toolSummary":"\"List files\""}},{"name":"read_file","args":{"Path":"/repo/README.md"}}]}
{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-02T04:16:11Z","content":"Created At: 2026-12-01T23:16:11-05:00\nCompleted At: 2026-12-01T23:16:12-05:00\nCommand exited with code 0.\nREADME.md"}
{"step_index":4,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-12-02T04:16:12Z","content":"","error":"file not found"}
{"step_index":5,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-12-02T04:17:00Z","content":"# Resuming from a compaction"}
{"step_index":6,"source":"SYSTEM","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-12-02T04:17:01Z","error":"API error (attempt 1): HTTP 503"}
`

func writeAntigravityTranscript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(antigravityTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRowsAntigravityMapping(t *testing.T) {
	if !SupportsDirectRows("antigravity") {
		t.Fatal("antigravity should be read directly")
	}
	rows, cursor := readRowsT(t, "antigravity", writeAntigravityTranscript(t), RowsOptions{})
	if cursor == "" {
		t.Fatal("no through cursor")
	}
	want := []struct{ id, kind string }{
		{"step:0", "user"},
		{"step:2#thinking", "thinking"},
		{"step:2", "assistant"},
		{"step:2#call:0", "tool"},
		{"step:2#call:1", "tool"},
		{"step:3", "tool"},
		{"step:4", "tool"},
		{"step:5", "compaction"},
		{"step:6", "system"},
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d (SYSTEM_MESSAGE omitted): %+v", len(rows), len(want), rows)
	}
	for n, w := range want {
		if rows[n].ID != w.id || rows[n].Kind != w.kind {
			t.Errorf("row %d = %s/%s, want %s/%s", n, rows[n].ID, rows[n].Kind, w.id, w.kind)
		}
	}
	if user, _ := rowByID(rows, "step:0"); user.Body != "List the repo" {
		t.Errorf("user body keeps the USER_REQUEST wrapper: %q", user.Body)
	}
	if call, _ := rowByID(rows, "step:2#call:0"); call.Title != "List files" || call.Detail != "ls -la" || call.Meta["tool_name"] != "run_command" {
		t.Errorf("tool call row: %+v", call)
	}
	if call, _ := rowByID(rows, "step:2#call:1"); call.Title != "read_file /repo/README.md" || call.Detail != "/repo/README.md" {
		t.Errorf("tool call row without a summary: %+v", call)
	}
	result, _ := rowByID(rows, "step:3")
	if strings.Contains(result.Body, "Created At") || result.Title != "Command exited with code 0." || result.IsError == nil || *result.IsError {
		t.Errorf("tool result row: %+v", result)
	}
	if failed, _ := rowByID(rows, "step:4"); failed.IsError == nil || !*failed.IsError || failed.Body != "file not found" {
		t.Errorf("failed tool row: %+v", failed)
	}
	if errRow, _ := rowByID(rows, "step:6"); errRow.IsError == nil || !*errRow.IsError || errRow.Body != "API error (attempt 1): HTTP 503" {
		t.Errorf("error row: %+v", errRow)
	}
}

// Row ids come from step_index, so a tail window returns the same ids as a
// full read.
func TestRowsAntigravityTailKeepsStepIDs(t *testing.T) {
	path := writeAntigravityTranscript(t)
	tail, _ := readRowsT(t, "antigravity", path, RowsOptions{Tail: 2})
	if len(tail) != 2 || tail[0].ID != "step:5" || tail[1].ID != "step:6" {
		t.Fatalf("tail rows = %+v", tail)
	}
}
