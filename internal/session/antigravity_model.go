package session

import (
	"fmt"
	"strings"
	"unicode"

	"al.essio.dev/pkg/shellescape"

	"github.com/asheshgoplani/agent-deck/internal/shellwords"
)

// applyAntigravityModel sets agy's --model on the session's launch command.
// The flag lives in the command itself, so start, restart (resume) and fork,
// which all rebuild from the command and keep --model, launch the same model.
// The value is shell-quoted, never interpreted. Use the IDs `agy models`
// prints (for example gemini-4-hydrogen-high or gemini-pro-orchestrator-neon):
// display names such as "Orchestrator (Neon)" contain characters the
// restart and fork rewriters refuse, so they are rejected here up front.
func (i *Instance) applyAntigravityModel(model string) error {
	if err := validateAntigravityModel(model); err != nil {
		return err
	}
	return i.setAntigravityFlag("--model", model)
}

// clearAntigravityModel removes --model from the launch command, so agy falls
// back to the model chosen in its own /model menu.
func (i *Instance) clearAntigravityModel() error {
	return i.setAntigravityFlag("--model", "")
}

// AntigravityLaunchModel returns the --model value of the session's launch
// command, or "" when none is set.
func (i *Instance) AntigravityLaunchModel() string {
	return i.antigravityFlagValue("--model")
}

// setAntigravityFlag replaces flag's value on the launch command, or drops the
// flag when value is empty. Callers validate value first.
func (i *Instance) setAntigravityFlag(flag, value string) error {
	if value == "" && strings.TrimSpace(i.Command) == "" {
		return nil
	}
	base, err := antigravityCommandWithoutFlag(i.antigravityCommand(), flag)
	if err != nil {
		return err
	}
	if value != "" {
		base += " " + flag + " " + shellescape.Quote(value)
	}
	i.Command = base
	return nil
}

// antigravityFlagValue returns the last value of flag (`--flag v` or
// `--flag=v`) on the session's launch command, or "" when none is set.
func (i *Instance) antigravityFlagValue(flag string) string {
	if i == nil || i.Tool != "antigravity" {
		return ""
	}
	return antigravityFlagValueFrom(i.antigravityCommand(), flag)
}

// antigravityLaunchModelFrom is the --model value of command, "" when none.
func antigravityLaunchModelFrom(command string) string {
	return antigravityFlagValueFrom(command, "--model")
}

func antigravityFlagValueFrom(command, flag string) string {
	tokens, ok := shellwords.Split(strings.TrimSpace(command))
	if !ok {
		return ""
	}
	value := ""
	for idx := 0; idx < len(tokens); idx++ {
		switch tok := tokens[idx]; {
		case tok == flag && idx+1 < len(tokens):
			value = tokens[idx+1]
			idx++
		case strings.HasPrefix(tok, flag+"="):
			value = strings.TrimPrefix(tok, flag+"=")
		}
	}
	return value
}

func validateAntigravityModel(model string) error {
	if model == "" || len(model) > 128 {
		return fmt.Errorf("antigravity model must be 1 to 128 characters")
	}
	if strings.HasPrefix(model, "-") {
		return fmt.Errorf("antigravity model %q must not start with '-'", model)
	}
	for _, r := range model {
		if unicode.IsControl(r) {
			return fmt.Errorf("antigravity model must not contain control characters")
		}
	}
	if antigravityTokenNeedsShell(model, true) {
		return fmt.Errorf("antigravity model %q has shell characters; use the model ID from `agy models` (for example gemini-pro-orchestrator-neon)", model)
	}
	return nil
}

// antigravityCommandWithoutFlag drops every flag (with its value) from a
// plain agy command. A command agent-deck cannot rewrite safely (shell syntax,
// or an executable that is not agy) is refused: set the flag in that command
// instead.
func antigravityCommandWithoutFlag(command, flag string) (string, error) {
	trimmed := strings.TrimSpace(command)
	if !antigravityBareLauncher(trimmed) {
		return "", fmt.Errorf("cannot set %s on Antigravity command %q: put it in the command itself", flag, trimmed)
	}
	tokens, ok := shellwords.Split(trimmed)
	if !ok {
		return "", fmt.Errorf("cannot parse Antigravity command %q", trimmed)
	}
	cmdStart := len(tokens) - len(shellwords.CommandWords(tokens))
	kept := make([]string, 0, len(tokens))
	for idx := 0; idx < len(tokens); idx++ {
		tok := tokens[idx]
		if idx > cmdStart && tok == flag {
			idx++ // skip paired value
			continue
		}
		if idx > cmdStart && strings.HasPrefix(tok, flag+"=") {
			continue
		}
		quoted, ok := quoteAntigravityToken(tok, true)
		if !ok {
			return "", fmt.Errorf("cannot rewrite Antigravity command %q: put %s in the command itself", trimmed, flag)
		}
		kept = append(kept, quoted)
	}
	return strings.Join(kept, " "), nil
}
