package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asheshgoplani/agent-deck/internal/session"
)

// filterBarFrame renders the filter bar and the brand mark with their escape
// codes, with one session in every status so each count pill is drawn.
func filterBarFrame() string {
	h := newSeamATestHome()
	h.width, h.height = 120, 30
	var instances []*session.Instance
	for _, status := range []session.Status{
		session.StatusRunning, session.StatusWaiting, session.StatusIdle,
		session.StatusStopped, session.StatusError,
	} {
		instances = append(instances, &session.Instance{ID: string(status), Title: string(status), Tool: "shell", Status: status})
	}
	for _, instance := range instances {
		h.flatItems = append(h.flatItems, session.Item{Type: session.ItemTypeSession, Session: instance})
	}
	h.instances = instances
	h.refreshSessionRenderSnapshot(instances)
	return h.renderFilterBar() + "\n" + RenderBrandMark() + "\n"
}

func assertEscapeGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "palette", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s frame differs\nwant: %q\ngot:  %q", name, want, got)
	}
}

func TestFilterBarPaletteGolden(t *testing.T) {
	forceTrueColorProfile()
	restorePalette(t)
	for _, palette := range []string{session.PaletteTokyoNight, session.PaletteTokyoMono} {
		for _, theme := range []string{"dark", "light"} {
			t.Run(palette+"/"+theme, func(t *testing.T) {
				SetPalette(palette)
				InitTheme(theme)
				assertEscapeGolden(t, "filter-bar-"+palette+"-"+theme, filterBarFrame())
			})
		}
	}
}

func restorePalette(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		SetPalette(session.PaletteTokyoNight)
		InitTheme("dark")
	})
}

// Tokyo Night's navy and blue-grey fills, as true-colour background codes.
var tokyoNightBackgrounds = []string{"48;2;36;40;59", "48;2;26;27;38", "48;2;65;72;104", "48;2;41;46;66"}

func TestTokyoMonoHomeHasNoNavyBackground(t *testing.T) {
	forceTrueColorProfile()
	restorePalette(t)
	SetPalette(session.PaletteTokyoMono)
	InitTheme("dark")

	h := newSeamATestHome()
	h.width, h.height = 120, 40
	dialog := NewNewDialog()
	dialog.SetSize(120, 40)
	dialog.Show()
	frame := filterBarFrame() + h.View() + dialog.View()
	for _, bg := range tokyoNightBackgrounds {
		if strings.Contains(frame, bg) {
			t.Errorf("frame paints Tokyo Night background %s", bg)
		}
	}
	if !strings.Contains(frame, "48;2;51;51;51") {
		t.Error("frame paints no Tokyo Mono surface")
	}
}

func TestSettingsPanelKeepsPalette(t *testing.T) {
	panel := NewSettingsPanel()
	config := &session.UserConfig{Palette: session.PaletteTokyoMono}
	panel.LoadConfig(config)
	panel.originalConfig = config
	if got := panel.GetConfig().Palette; got != session.PaletteTokyoMono {
		t.Errorf("saved palette = %q, want %q", got, session.PaletteTokyoMono)
	}
}
