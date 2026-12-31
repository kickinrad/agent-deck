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
