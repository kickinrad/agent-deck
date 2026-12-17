package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	maxPersonasShown = 10
	// personaGroup is the group a persona session is pre-filed under.
	personaGroup = "personas"
)

// PersonaPicker is an overlay that filters the folders of ~/.personas and
// hands the selected one to the new-session dialog.
type PersonaPicker struct {
	visible    bool
	queryInput textinput.Model
	root       string
	all        []string
	results    []string
	cursor     int
	width      int
	height     int
	errMsg     string
}

// NewPersonaPicker constructs a picker over ~/.personas.
func NewPersonaPicker() *PersonaPicker {
	ti := textinput.New()
	ti.Placeholder = "filter personas"
	ti.CharLimit = 128
	ti.Width = 40
	return &PersonaPicker{queryInput: ti}
}

// Show rescans the personas folder and opens the picker.
func (p *PersonaPicker) Show() {
	p.visible = true
	p.cursor = 0
	p.queryInput.SetValue("")
	p.queryInput.Focus()
	p.scan()
	p.filter()
}

// scan lists the persona folders. Dot entries (.git, .claude, .worktrees, …)
// are tooling, not personas.
func (p *PersonaPicker) scan() {
	p.all, p.errMsg = nil, ""
	home, err := os.UserHomeDir()
	if err != nil {
		p.errMsg = err.Error()
		return
	}
	p.root = filepath.Join(home, ".personas")
	entries, err := os.ReadDir(p.root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			p.errMsg = err.Error()
		}
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		// Stat follows symlinks, so a linked persona folder counts.
		if info, err := os.Stat(filepath.Join(p.root, e.Name())); err == nil && info.IsDir() {
			p.all = append(p.all, e.Name())
		}
	}
}

func (p *PersonaPicker) filter() {
	q := strings.ToLower(strings.TrimSpace(p.queryInput.Value()))
	p.results = nil
	for _, name := range p.all {
		if strings.Contains(strings.ToLower(name), q) {
			p.results = append(p.results, name)
		}
	}
	p.cursor = 0
}

// Hide closes the picker.
func (p *PersonaPicker) Hide() {
	p.visible = false
	p.queryInput.Blur()
}

// IsVisible reports whether the picker is currently shown.
func (p *PersonaPicker) IsVisible() bool { return p != nil && p.visible }

// Selected returns the highlighted persona's name and folder, or two empty
// strings when nothing matches.
func (p *PersonaPicker) Selected() (name, path string) {
	if p.cursor < 0 || p.cursor >= len(p.results) {
		return "", ""
	}
	name = p.results[p.cursor]
	return name, filepath.Join(p.root, name)
}

// SetSize updates the dialog viewport for centering.
func (p *PersonaPicker) SetSize(width, height int) {
	p.width = width
	p.height = height
}

// Update processes a key event and refilters when the query changes.
func (p *PersonaPicker) Update(msg tea.KeyMsg) (*PersonaPicker, tea.Cmd) {
	switch msg.String() {
	case "up", "ctrl+p":
		if p.cursor > 0 {
			p.cursor--
		}
		return p, nil
	case "down", "ctrl+n":
		if p.cursor < len(p.results)-1 {
			p.cursor++
		}
		return p, nil
	}

	prev := p.queryInput.Value()
	var cmd tea.Cmd
	p.queryInput, cmd = p.queryInput.Update(msg)
	if p.queryInput.Value() != prev {
		p.filter()
	}
	return p, cmd
}

// View renders the overlay, centered in the viewport.
func (p *PersonaPicker) View() string {
	if !p.visible {
		return ""
	}

	var list string
	switch {
	case p.errMsg != "":
		list = lipgloss.NewStyle().Foreground(ColorRed).Render("⚠ " + p.errMsg)
	case len(p.all) == 0:
		list = lipgloss.NewStyle().Foreground(ColorTextDim).Render("no persona folders in ~/.personas")
	case len(p.results) == 0:
		list = lipgloss.NewStyle().Foreground(ColorTextDim).Render("(no matches)")
	default:
		list = p.renderResults()
	}

	content := lipgloss.JoinVertical(
		lipgloss.Left,
		DialogTitleStyle.Render("Personas"),
		"",
		p.queryInput.View(),
		"",
		list,
		"",
		lipgloss.NewStyle().Foreground(ColorComment).Render("↑/↓ navigate │ Enter choose │ Esc cancel"),
	)

	dialog := renderSurfaceBox(DialogBoxStyle.Width(fitDialogWidth(60, 40, p.width)), content)
	return lipgloss.Place(p.width, p.height, lipgloss.Center, lipgloss.Center, dialog)
}

// renderResults draws a window of rows that follows the cursor.
func (p *PersonaPicker) renderResults() string {
	rowStyle := lipgloss.NewStyle().Foreground(ColorText).Padding(0, 1)
	selStyle := lipgloss.NewStyle().Foreground(ColorBg).Background(ColorAccent).Bold(true).Padding(0, 1)

	start := max(0, p.cursor-maxPersonasShown+1)
	end := min(len(p.results), start+maxPersonasShown)
	rows := make([]string, 0, maxPersonasShown+1)
	for i := start; i < end; i++ {
		if i == p.cursor {
			rows = append(rows, selStyle.Render(p.results[i]))
		} else {
			rows = append(rows, rowStyle.Render(p.results[i]))
		}
	}
	if extra := len(p.results) - end; extra > 0 {
		rows = append(rows, lipgloss.NewStyle().Foreground(ColorTextDim).
			Render(fmt.Sprintf("  (+%d more)", extra)))
	}
	return strings.Join(rows, "\n")
}

// openPersonaSession opens the local new-session dialog pre-filled for a
// persona, leaving tool, model and effort to the user.
func (h *Home) openPersonaSession(name, path string) tea.Cmd {
	cmd := h.openLocalNewSessionDialog()
	d := h.newDialog
	d.SetParentGroupOverride(personaGroup, personaGroup)
	d.nameInput.SetValue(name)
	d.nameInput.CursorEnd()
	d.SetPath(path)
	if d.worktreeEnabled && d.branchAutoSet {
		d.autoBranchFromName()
	}
	return cmd
}

func (h *Home) handlePersonaPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		h.personaPicker.Hide()
	case "enter":
		name, path := h.personaPicker.Selected()
		h.personaPicker.Hide()
		if name != "" {
			return h, h.openPersonaSession(name, path)
		}
	default:
		var cmd tea.Cmd
		h.personaPicker, cmd = h.personaPicker.Update(msg)
		return h, cmd
	}
	return h, nil
}
