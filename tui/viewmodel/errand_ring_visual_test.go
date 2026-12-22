package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/tui/fileicons"
	"crude/tui/rendering"
)

// Dedicated tuishot fixture for the Errand usage ring. Only the usage reading
// is fixed; the terminal font probe, rail layout and paint are the product's.
// F2 to F6 show 72, 100, 15, 0 and 38 percent. F7 switches theme.
// F9 checks the painted rail.
func TestErrandRingVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ERRAND_RING") != "1" {
		t.Skip("dedicated sequential native capture")
	}
	// testhome isolates Windows Terminal settings. Mirror only the face
	// selected for this capture in a disposable profile, never the user's.
	if face := os.Getenv("CRUDE_VISUAL_WT_FACE"); face != "" {
		profile := t.TempDir()
		t.Setenv("USERPROFILE", profile)
		local := filepath.Join(profile, "AppData", "Local")
		t.Setenv("LOCALAPPDATA", local)
		dir := filepath.Join(local, "Microsoft", "Windows Terminal")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		settings := fmt.Sprintf(`{"profiles":[{"guid":%q,"font":{"face":%q}}]}`, os.Getenv("WT_PROFILE_ID"), face)
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fileicons.Warm()
	app, _ := newRealShellApp(t)
	model := &errandRingVisual{captureShell: captureShell{app}, percent: 72, t: t}
	model.keepReading()
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.StopAsyncIO()
	result := "PASS errand ring " + model.painted
	if model.failure != "" {
		result = "FAIL errand ring: " + model.failure
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, []byte(result+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if model.failure != "" {
		t.Fatal(model.failure)
	}
}

type errandRingVisual struct {
	captureShell
	percent int
	t       *testing.T
	ready   bool
	light   bool
	failure string
	painted string
}

func (m *errandRingVisual) Init() tea.Cmd {
	// newRealShellApp sent its synthetic size before there was a writer.
	// Repeat the product probe only for the native-image capture.
	if os.Getenv("CRUDE_VISUAL_EXPECT_GRAPHICS") == "1" {
		return tea.Batch(m.App.Init(), m.App.probeTerminalImages())
	}
	return m.App.Init()
}

func (m *errandRingVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		percents := map[rune]int{tea.KeyF2: 72, tea.KeyF3: 100, tea.KeyF4: 15, tea.KeyF5: 0, tea.KeyF6: 38}
		if percent, ok := percents[key.Code]; ok {
			m.percent = percent
			m.keepReading()
			return m, nil
		}
		if key.Code == tea.KeyF7 {
			m.light = !m.light
			preset := "dark"
			if m.light {
				preset = "light"
			}
			m.App.ApplyThemePreset(preset)
			return m, nil
		}
		if key.Code == tea.KeyF9 {
			m.check()
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	m.keepReading()
	markCaptureReady(m.t, m.App, &m.ready)
	return m, cmd
}

// keepReading keeps one sign-in whose provider reports no plan, so the
// fixture stays offline, and gives it the reading a provider would return.
// Opening the workspace replaces the workspace and reads the sign-ins anew.
func (m *errandRingVisual) keepReading() {
	ws := wsOf(m.App)
	if ws == nil {
		return
	}
	if _, ok := ws.AllAccounts()["home"]; !ok {
		cfg := testAccountConfig()
		cfg.Accounts["home"] = provider.Account{ID: "home", Label: "Home", OAuth: &provider.OAuthCredentials{}}
		ws.SetBackendConfig(cfg, os.Getenv("HOME"))
		m.App.syncHeaderUsage()
	}
	if a := m.App.errand.usage.selected; a != nil && a.remaining != m.percent {
		a.remaining, a.detail = m.percent, fmt.Sprintf("%d%% left", m.percent)
		m.App.forceFrame()
	}
}

// check reads the last painted frame, never View, so the capture keeps the
// frame it photographed.
func (m *errandRingVisual) check() {
	r := m.App.errandGlyphRect()
	if r.W != 3 {
		m.failure = fmt.Sprintf("the Errand star is %d cells wide", r.W)
		return
	}
	buf := m.App.mainSurf.Buffer()
	if os.Getenv("CRUDE_VISUAL_EXPECT_GRAPHICS") == "1" {
		g := m.App.terminalGraphics()
		if len(m.App.images.placements) != 1 || os.Getenv("CRUDE_VISUAL_EXPECT_SIXEL") == "1" && g.Protocol != tea.ImageSixel {
			m.failure = fmt.Sprintf("graphics %+v, %d placements", g, len(m.App.images.placements))
			return
		}
		p := m.App.images.placements[0]
		if p.Columns != 4 || p.Rows != 3 || p.Protocol != g.Protocol || !p.Image.Supports(g.Protocol) {
			m.failure = fmt.Sprintf("wrong ring placement %+v", p)
			return
		}
		for y := range p.Rows {
			for i := range p.Columns {
				c := buf.Get(r.X+i, r.Y-1+y)
				if c.Content != rendering.ImagePlaceholder(p.Image.ID(), y, i) || c.Width != 1 {
					m.failure = fmt.Sprintf("wrong native ring cell %d: %q", i, c.Content)
					return
				}
			}
		}
		m.painted = fmt.Sprintf("native %dx%d pixels, %d%%, display aspect %.3f", p.Columns*p.CellWidth, p.Rows*p.CellHeight, m.percent, m.App.images.pictures.ringSpec.DisplayAspect)
		return
	}
	var cells [3]rune
	for i := range cells {
		cells[i] = buf.Get(r.X+i, r.Y+(r.H-1)/2).Char
	}
	m.painted = fmt.Sprintf("%U", cells)
	crude := fileicons.CrudeFont(nil)
	if want := os.Getenv("CRUDE_VISUAL_EXPECT_CRUDE_FONT") == "1"; want != crude {
		m.failure = fmt.Sprintf("Crude font detected = %v", crude)
		return
	}
	if !crude {
		if cells[0] < 0x2800 || cells[0] > 0x28ff || cells[2] < 0x2800 || cells[2] > 0x28ff {
			m.failure = fmt.Sprintf("rail cells %U have no Braille fallback", cells)
		}
		return
	}
	ring := func(star int) (want [3]rune) {
		for i := range want {
			want[i] = fileicons.CrudeRing + rune((star*3+i)*fileicons.CrudeRingStride+m.percent)
		}
		return want
	}
	if cells != ring(0) && cells != ring(1) {
		m.failure = fmt.Sprintf("rail cells %U are not the %d%% ring %U", cells, m.percent, ring(0))
	}
}
