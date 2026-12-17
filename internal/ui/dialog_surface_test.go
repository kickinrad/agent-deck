package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// A styled span ends in an SGR reset, which drops the box background for the
// rest of the line unless the surface fill is re-established (#2449).
func TestFittedDialogKeepsSurfaceAfterInnerResets(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	row := lipgloss.NewStyle().Foreground(ColorRed).Render("styled") + " tail"
	got := renderFittedDialog(DialogBoxStyle.Width(30), 0, dialogSections{body: []string{row}})

	if want := "styled\x1b[0m" + surfaceBackgroundSGR(); !strings.Contains(got, want) {
		t.Fatalf("surface not restored after inner reset: %q", got)
	}
}
