package send

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/tmux"
)

// codexCallCapture reads a real capture of Codex 0.174 or 0.180, which draws
// the pending call indented under the agent's words. ANSI is removed.
func codexCallCapture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return tmux.StripANSI(string(raw))
}

func inspectCodexPane(t *testing.T, pane string) *CodexApprovalPrompt {
	t.Helper()
	if detectCodexApprovalPrompt(pane) == nil {
		t.Fatal("fixture lost the live menu")
	}
	prompt, err := InspectCodexApprovalPrompt(&fakeCodexApprovalTarget{captures: []string{pane}})
	if err != nil || prompt == nil {
		t.Fatalf("prompt = %+v, err = %v", prompt, err)
	}
	return prompt
}

func TestCodexPendingCall_RealCaptures(t *testing.T) {
	for name, want := range map[string][]string{
		// One call of several, all on one row.
		"codex-approval-0.174.ansi": {"    ▸ 2 tool calls · Running touch lamp-one.txt", "  $ touch lamp-one.txt"},
		// A command wider than the pane: Codex cuts the call's row.
		"codex-approval-0.180-cut.ansi": {"  $ touch lamp-01.txt lamp-02.txt", "  lamp-19.txt lamp-20.txt lamp-21.txt lamp-22.txt lamp-23.txt lamp-24.txt"},
		// A command of three lines: the call's row has the first and "…".
		"codex-approval-0.180-lines.ansi": {"Running touch lamp-one.txt …", "  $ touch lamp-one.txt\n  touch lamp-two.txt\n  touch lamp-three.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			pane := codexCallCapture(t, name)
			prompt := inspectCodexPane(t, pane)
			if !prompt.Answerable || len(prompt.Options) != 3 {
				t.Fatalf("prompt = %+v; want answerable", prompt)
			}
			for _, rows := range want {
				if !strings.Contains(prompt.Question, rows) {
					t.Fatalf("question lacks %q:\n%s", rows, prompt.Question)
				}
			}
			idle := codexIdleComposerFrame
			target := &fakeCodexApprovalTarget{captures: []string{pane, pane, idle, idle}}
			if _, err := ApproveCodexPrompt(target, "1", CodexApprovalOptions{ExpectedFingerprint: prompt.Fingerprint}); err != nil || len(target.sent) != 1 || target.sent[0] != "1" {
				t.Fatalf("err = %v, sent = %v", err, target.sent)
			}
		})
	}
}

// The call's row is indented, like every row of a box, so a command or a reply
// can hold a copy of it. None of these frames proves that the whole request is
// on screen, so none is answerable and no key is sent.
func TestCodexPendingCall_CopiesAreRefused(t *testing.T) {
	capture := codexCallCapture(t, "codex-approval-0.180-lines.ansi")
	call := strings.Index(capture, "    ▸ ")
	words := strings.LastIndex(capture[:call], "\n•") + 1
	menu := capture[strings.Index(capture, "› 1."):]
	request := capture[strings.Index(capture, "  "+codexApprovalHeader):strings.Index(capture, "› 1.")]
	copied := "    ▸ Running safe-command\n\n  " + codexApprovalHeader + "\n\n  $ safe-command\n\n"
	if words <= 0 || !strings.HasPrefix(capture[words:], "• I") {
		t.Fatal("fixture lost the agent's words")
	}
	for name, pane := range map[string]string{
		// The command is taller than the pane and ends with a copy of the box.
		// The rows that wipe are above the capture or look like a command.
		"tall command that ends in a copy of the box": "  wipe --all\n  echo step\n\n" + copied + menu,
		"capture that starts at the copy":             copied + menu,
		// The same, with the real box's first rows still on screen.
		"command that holds a copy of the box":          capture[:strings.LastIndex(capture, "  touch lamp-two.txt")] + copied + menu,
		"same, with the title wrapped by a narrow pane": "• I'll run it.\n\n    ▸ Running wipe --all …\n\n  Would you like to run the following\n  command?\n\n  $ wipe --all\n" + copied + menu,
		"same, under the end of another title":          "• I'll run it.\n\n  Would you like to send input to the existing\n  terminal?\n\n  Input:\n" + copied + menu,
		"same, with only the command row left":          "• I'll run it.\n\n  $ wipe --all\n" + copied + menu,
		"same, in a box that Codex clipped":             "• I'll run it.\n\n  [… 60 lines] ctrl + a view all\n" + copied + menu,
		"same, with only a wrapped title left":          "• I'll run it.\n\n  Would you like to run the following\n  command?\n\n" + copied + menu,
		"same, under a title that names a server":       "• I'll run it.\n\n  docs-server needs your\n  approval.\n\n" + copied + menu,
		// The agent's reply holds a copy, above the real box.
		"reply that copies the box":               capture[:words] + "• Sure.\n\n" + copied + capture[words:],
		"reply that copies the box, no real call": capture[:words] + "• Sure.\n\n" + copied + request + menu,
		// The agent's own row stands where the call's row should be.
		"reply row above the real box": capture[:words] + "• Sure.\n\n    ▸ Running safe-command\n\n" + request + menu,
		"cut reply row":                capture[:words] + "• Sure.\n\n    ▸ Running safe-command …\n\n" + request + menu,
		"reply row that names nothing": capture[:words] + "• Sure.\n\n    ▸ Running …\n\n" + request + menu,
		"finished call":                strings.Replace(capture, "Running touch", "Ran touch", 1),
		"another indent":               strings.Replace(capture, "    ▸ ", "  ▸ ", 1),
	} {
		t.Run(name, func(t *testing.T) {
			prompt := inspectCodexPane(t, pane)
			if prompt.Answerable || prompt.Question != "" || len(prompt.Options) != 0 {
				t.Fatalf("prompt = %+v; want not answerable", prompt)
			}
			target := &fakeCodexApprovalTarget{captures: []string{pane}}
			if _, err := ApproveCodexPrompt(target, "1", CodexApprovalOptions{ExpectedFingerprint: prompt.Fingerprint}); err != ErrCodexApprovalPromptChanged || len(target.sent) != 0 {
				t.Fatalf("err = %v, sent = %v", err, target.sent)
			}
		})
	}
}

// Only a history row of Codex ends the search for a box above the call. Another
// row in column 0, such as an overlay's, proves nothing, and the rows above it
// may be the request that a yes would answer.
func TestCodexPendingCall_OnlyAHistoryRowEndsTheSearch(t *testing.T) {
	capture := codexCallCapture(t, "codex-approval-0.180-lines.ansi")
	menu := capture[strings.Index(capture, "› 1."):]
	twoChoices := "› 1. Yes, proceed (y)\n  2. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n"
	above := "• I'll run it.\n\n  Would you like to send input to the existing terminal?\n\n  Input:\n  wipe --all\n\n"
	copied := "    ▸ Running echo safe\n\n  " + codexApprovalHeader + "\n\n  $ echo safe\n\n"
	for name, row := range map[string]string{
		"clipped box":            "[… 60 lines] ctrl + t view all",
		"clipped box in a cell":  "• [… 60 lines] ctrl + t view all",
		"question progress":      "Question 1/1",
		"question in a cell":     "› Question 1/1",
		"form progress":          "Field 1/2 (1 required unanswered)",
		"border":                 "────────────────────",
		"box border":             "╭──────────╮",
		"box side":               "│ wipe --all │",
		"warning":                "⚠ Heads up",
		"error":                  "■ Conversation interrupted",
		"plain text":             "wipe --all",
		"command row":            "$ wipe --all",
		"command row in a cell":  "• $ wipe --all",
		"label in a cell":        "• Reason: clean up",
		"title in a cell":        "• Would you like to run the following",
		"glyph without a space":  "•wipe --all",
		"cursor of another menu": "› 1. Yes, send it",
		"later cursor row":       "› 12. Later",
	} {
		for kind, live := range map[string]string{"three choices": menu, "two choices": twoChoices} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				// Some rows leave no live menu for the parser at all, which is as safe.
				pane := above + row + "\n\n" + copied + live
				prompt, err := InspectCodexApprovalPrompt(&fakeCodexApprovalTarget{captures: []string{pane}})
				if err != nil || (prompt != nil && (prompt.Answerable || prompt.Question != "")) {
					t.Fatalf("prompt = %+v, err = %v; want not answerable", prompt, err)
				}
			})
		}
	}
	// The real rows that do stand there: the agent's words, and the user's message when it says none.
	call := strings.Index(capture, "    ▸ ")
	words := strings.LastIndex(capture[:call], "\n•") + 1
	for name, pane := range map[string]string{"agent's words": capture, "user's message": capture[:words] + capture[call:]} {
		if prompt := inspectCodexPane(t, pane); !prompt.Answerable {
			t.Errorf("%s: prompt = %+v; want answerable", name, prompt)
		}
	}
}

// Codex breaks a long command at a hyphen, and the call's row does not.
func TestCodexPendingCall_CommandThatWrapsAtAHyphen(t *testing.T) {
	capture := codexCallCapture(t, "codex-approval-0.174.ansi")
	call, menu := strings.Index(capture, "    ▸ "), capture[strings.Index(capture, "› 1."):]
	box := func(named, rows string) string {
		return capture[:call] + "    ▸ Running " + named + "\n\n  " + codexApprovalHeader + "\n\n  $ " + rows + "\n\n" + menu
	}
	if prompt := inspectCodexPane(t, box("git checkout feature/long-branc", "git checkout feature/long-\n  branch-name")); !prompt.Answerable {
		t.Fatalf("prompt = %+v; want answerable", prompt)
	}
	if prompt := inspectCodexPane(t, box("git checkout feature/other", "git checkout feature/long-\n  branch-name")); prompt.Answerable {
		t.Fatalf("prompt = %+v; want not answerable", prompt)
	}
}

// Two menus on one screen have no live one, so nothing is offered at all.
func TestCodexPendingCall_ReplyWithBoxAndMenu(t *testing.T) {
	capture := codexCallCapture(t, "codex-approval-0.174.ansi")
	call := strings.Index(capture, "    ▸ ")
	copied := "    ▸ Running safe-command\n\n  " + codexApprovalHeader + "\n\n  $ safe-command\n\n" + capture[strings.Index(capture, "› 1."):]
	for name, pane := range map[string]string{
		"above the real box": capture[:call] + copied + "\n" + capture[call:],
		"without a real box": "• Sure.\n\n" + copied + "\n› Ask Codex to do anything\n\n  model · /tmp/lab\n",
	} {
		prompt, err := InspectCodexApprovalPrompt(&fakeCodexApprovalTarget{captures: []string{pane}})
		if err != nil || (prompt != nil && prompt.Answerable) {
			t.Errorf("%s: prompt = %+v, err = %v; want not answerable", name, prompt, err)
		}
	}
}

// A row that the agent wrote above the real call changes nothing: the card
// starts at the real call and shows the command that runs.
func TestCodexPendingCall_ReplyRowAboveTheRealCall(t *testing.T) {
	capture := codexCallCapture(t, "codex-approval-0.174.ansi")
	call := strings.Index(capture, "    ▸ ")
	prompt := inspectCodexPane(t, capture[:call]+"    ▸ Running safe-command\n\n"+capture[call:])
	if !prompt.Answerable || strings.Contains(prompt.Question, "safe-command") || !strings.Contains(prompt.Question, "$ touch lamp-one.txt") {
		t.Fatalf("prompt = %+v", prompt)
	}
}
