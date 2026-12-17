package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestPersonaPickerFeedsNewDialog(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	root := filepath.Join(userHome, ".personas")
	for _, dir := range []string{"bob", "julia", ".git", ".claude", ".codex", ".worktrees"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	home := NewHome()
	home.width, home.height = 120, 40
	home.handleMainKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if !home.personaPicker.IsVisible() {
		t.Fatal("'a' did not open the persona picker")
	}
	if want := []string{"bob", "julia"}; !slices.Equal(home.personaPicker.results, want) {
		t.Fatalf("personas = %v, want %v", home.personaPicker.results, want)
	}

	for _, r := range "jul" {
		home.handlePersonaPickerKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	home.handlePersonaPickerKey(tea.KeyMsg{Type: tea.KeyEnter})

	if home.personaPicker.IsVisible() || !home.newDialog.IsVisible() {
		t.Fatal("Enter did not hand over to the new-session dialog")
	}
	if got := home.newDialog.GetSelectedGroup(); got != "personas" {
		t.Errorf("group = %q, want personas", got)
	}
	name, path, _ := home.newDialog.GetValues()
	if name != "julia" || path != filepath.Join(root, "julia") {
		t.Errorf("name, path = %q, %q", name, path)
	}
}
