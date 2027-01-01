package theme

import (
	"image/color"
	"math"
	"reflect"
	"testing"
)

func TestFromPreset(t *testing.T) {
	if got := FromPreset("light").Name; got != "light" {
		t.Fatalf("light preset name=%q", got)
	}
	if got := FromPreset("high-contrast").Name; got != "high-contrast" {
		t.Fatalf("hc preset name=%q", got)
	}
	if got := FromPreset("warm").Name; got != "warm" {
		t.Fatalf("warm preset name=%q", got)
	}
	if got := FromPreset("midnight").Name; got != "midnight" {
		t.Fatalf("midnight preset name=%q", got)
	}
	if got := FromPreset("").Name; got != "dark" {
		t.Fatalf("default preset name=%q", got)
	}
	if got := FromPreset("HC").Name; got != "high-contrast" {
		t.Fatalf("alias preset name=%q", got)
	}
	if got := FromPreset("sepia").Name; got != "warm" {
		t.Fatalf("warm alias preset name=%q", got)
	}
	if got := FromPreset("nord").Name; got != "midnight" {
		t.Fatalf("midnight alias preset name=%q", got)
	}
}

func TestAllPresetsMatchCanonicalNames(t *testing.T) {
	presets := AllPresets()
	if len(presets) != len(AllPresetNames) {
		t.Fatalf("AllPresets len=%d want %d", len(presets), len(AllPresetNames))
	}
	for i, name := range AllPresetNames {
		if presets[i].Name != name {
			t.Fatalf("preset[%d]=%q want %q", i, presets[i].Name, name)
		}
		if FromPreset(name).Name != name {
			t.Fatalf("FromPreset(%q)=%q", name, FromPreset(name).Name)
		}
	}
}

func TestReferenceThemesShareMetricsAndGlyphs(t *testing.T) {
	for _, th := range AllPresets() {
		if th.Metrics != DefaultMetrics() {
			t.Fatalf("%s metrics diverged: %#v", th.Name, th.Metrics)
		}
		if th.Glyphs != DefaultGlyphs() {
			t.Fatalf("%s glyphs diverged: %#v", th.Name, th.Glyphs)
		}
		if th.Type != DefaultTypography() {
			t.Fatalf("%s typography diverged: %#v", th.Name, th.Type)
		}
		if th.Spacing.PadLR != 1 || th.Spacing.ButtonGap != 2 {
			t.Fatalf("%s spacing diverged: %#v", th.Name, th.Spacing)
		}
	}
}

func TestHighContrastDiffersFromDarkAndLight(t *testing.T) {
	hc := DefaultHighContrast()
	dark := DefaultDark()
	light := DefaultLight()
	if PresetName(hc) != "high-contrast" {
		t.Fatalf("preset=%q", PresetName(hc))
	}
	if hc.Colors.Bg == dark.Colors.Bg {
		t.Fatal("hc bg should differ from dark")
	}
	if hc.Colors.Bg == light.Colors.Bg {
		t.Fatal("hc bg should differ from light")
	}
}

func TestWarmAndMidnightDifferFromExisting(t *testing.T) {
	warm := DefaultWarm()
	midnight := DefaultMidnight()
	dark := DefaultDark()
	if warm.Colors.Bg == dark.Colors.Bg {
		t.Fatal("warm bg should differ from dark")
	}
	if midnight.Colors.Bg == dark.Colors.Bg {
		t.Fatal("midnight bg should differ from dark")
	}
	if warm.Colors.Bg == midnight.Colors.Bg {
		t.Fatal("warm and midnight backgrounds should differ")
	}
	if warm.Colors.Accent == midnight.Colors.Accent {
		t.Fatal("warm and midnight accents should differ")
	}
}

// TestAllPresetsHaveCompleteTokens walks every required Colors field (including
// nested Code/Spinner/Diff/Tree) and fails if any is nil or fully transparent
// zero, which would paint as black-on-black in the terminal.
func TestAllPresetsHaveCompleteTokens(t *testing.T) {
	for _, th := range AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			assertColorsComplete(t, reflect.ValueOf(th.Colors), "Colors")
		})
	}
}

func assertColorsComplete(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			assertColorsComplete(t, v.Field(i), path+"."+field.Name)
		}
	case reflect.Interface:
		if v.IsNil() {
			t.Fatalf("%s is nil", path)
			return
		}
		c, ok := reflect.TypeAssert[color.Color](v)
		if !ok {
			t.Fatalf("%s is not color.Color", path)
			return
		}
		if colorUnset(c) {
			t.Fatalf("%s is unset/zero transparent", path)
		}
	default:
		// Non-color fields should not appear in Colors; ignore.
	}
}

func colorUnset(c color.Color) bool {
	if c == nil {
		return true
	}
	r, g, b, a := c.RGBA()
	return r == 0 && g == 0 && b == 0 && a == 0
}

// Contrast threshold rationale:
//   - Fg/Bg: WCAG 2.1 AA for normal text requires 4.5:1. Terminal body text is
//     dense and small, so we keep that bar.
//   - Accent/Bg: WCAG AA for UI components / large text is 3:1. Accents are
//     emphasis chrome (headers, prompts), not body copy, so 3:1 is the right bar.
const (
	minFgBgContrast     = 4.5
	minAccentBgContrast = 3.0
)

func TestAllPresetsReadableContrast(t *testing.T) {
	for _, th := range AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			fgBg := contrastRatio(th.Colors.Fg, th.Colors.Bg)
			if fgBg < minFgBgContrast {
				t.Fatalf("Fg/Bg contrast=%.2f want >= %.1f", fgBg, minFgBgContrast)
			}
			accentBg := contrastRatio(th.Colors.Accent, th.Colors.Bg)
			if accentBg < minAccentBgContrast {
				t.Fatalf("Accent/Bg contrast=%.2f want >= %.1f", accentBg, minAccentBgContrast)
			}
		})
	}
}

func TestPresetEditorAndChromeHaveReadableInk(t *testing.T) {
	for _, th := range AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			c := th.Colors
			for _, pair := range []struct {
				name   string
				fg, bg color.Color
			}{
				{"menu text", c.Fg, c.PopupBg}, {"menu title", c.PopupTitle, c.PopupBg},
				{"secondary button", c.PopupButtonFg, c.PopupButtonBg},
				{"selected text", c.TextSelectionFg, c.TextSelection},
				{"file tree selection", c.Tree.SelectedFg, c.Tree.SelectedBg},
				{"file tree cursor", c.Tree.CursorFg, c.Tree.CursorBg},
				{"code comments", c.Code.Comment, c.Code.Bg},
			} {
				if ratio := contrastRatio(pair.fg, pair.bg); ratio < minFgBgContrast {
					t.Errorf("%s contrast %.2f; want %.1f", pair.name, ratio, minFgBgContrast)
				}
			}
			if sameRGB(c.StatusGit, c.Muted) {
				t.Error("Git shares Performance's hue")
			}
		})
	}
}

func contrastRatio(a, b color.Color) float64 {
	l1 := relativeLuminance(a)
	l2 := relativeLuminance(b)
	lighter := math.Max(l1, l2)
	darker := math.Min(l1, l2)
	return (lighter + 0.05) / (darker + 0.05)
}

func relativeLuminance(c color.Color) float64 {
	r16, g16, b16, _ := c.RGBA()
	rf := srgbChannel(float64(r16) / 65535.0)
	gf := srgbChannel(float64(g16) / 65535.0)
	bf := srgbChannel(float64(b16) / 65535.0)
	return 0.2126*rf + 0.7152*gf + 0.0722*bf
}

func srgbChannel(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func TestAllPresetsButtonTokensDistinctFromAccent(t *testing.T) {
	// PopupButtonBg must differ from Accent so unfocused secondary action-bar
	// buttons cannot be confused with keyboard-focused / primary Accent fills.
	for _, th := range AllPresets() {
		if sameRGB(th.Colors.PopupButtonBg, th.Colors.Accent) {
			t.Fatalf("%s PopupButtonBg equals Accent — action-bar focus becomes ambiguous", th.Name)
		}
		if sameRGB(th.Colors.Selection, th.Colors.Accent) {
			t.Fatalf("%s Selection equals Accent — list focus vs selection collapses", th.Name)
		}
	}
}

func TestDarkTextSelectionIsNeutralGrayAndReadable(t *testing.T) {
	th := DefaultDark()
	r, g, b, _ := th.Colors.TextSelection.RGBA()
	if r != g || g != b {
		t.Fatalf("dark text-selection fill must be neutral gray, got RGB %d,%d,%d", r, g, b)
	}
	for _, background := range []color.Color{th.Colors.Bg, th.Colors.PopupBg, th.Colors.SubPaneBg} {
		if ratio := contrastRatio(th.Colors.TextSelection, background); ratio < 1.5 {
			t.Fatalf("gray selection must remain distinct from its surface: %.2f:1", ratio)
		}
	}
	if ratio := contrastRatio(th.Colors.TextSelectionFg, th.Colors.TextSelection); ratio < 4.5 {
		t.Fatalf("gray selection ink must remain readable: %.2f:1", ratio)
	}
}

func TestHighContrastTextSelectionRemainsDistinct(t *testing.T) {
	th := DefaultHighContrast()
	for _, background := range []color.Color{th.Colors.Bg, th.Colors.PopupBg, th.Colors.SubPaneBg} {
		if ratio := contrastRatio(th.Colors.TextSelection, background); ratio < 3 {
			t.Fatalf("high-contrast selection lacks distinction: %.2f:1", ratio)
		}
	}
	if ratio := contrastRatio(th.Colors.TextSelectionFg, th.Colors.TextSelection); ratio < 4.5 {
		t.Fatalf("high-contrast selection ink is unreadable: %.2f:1", ratio)
	}
}

func sameRGB(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return ar == br && ag == bg && ab == bb
}

// Every ink reads on every surface that it can be on, lines stay quieter than
// text, and no two signals look alike. A theme that breaks one of these looks
// worse than the default.
func TestAllPresetsKeepTheDesignOfTheDefault(t *testing.T) {
	for _, th := range AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			c := th.Colors
			inks := map[string]color.Color{
				"text": c.Fg, "muted": c.Muted, "accent": c.Accent, "link": c.Accent2, "git": c.StatusGit,
				"success": c.Success, "error": c.Error, "warning": c.Warning, "folder": c.Tree.DirFg,
				"keyword": c.Code.Keyword, "string": c.Code.String, "number": c.Code.Number, "comment": c.Code.Comment,
				"function": c.Code.Function, "type": c.Code.Type, "operator": c.Code.Operator, "property": c.Code.Property,
			}
			surfaces := map[string]color.Color{
				"page": c.Bg, "window": c.PopupBg, "field": c.PopupSubtleBg, "pointer": c.Hover, "current row": c.Selection, "side pane": c.SubPaneBg,
			}
			for ink, fg := range inks {
				for surface, bg := range surfaces {
					if ratio := contrastRatio(fg, bg); ratio < minFgBgContrast {
						t.Errorf("%s on %s: contrast %.2f", ink, surface, ratio)
					}
				}
			}
			for name, pair := range map[string][2]color.Color{"added line": {c.Fg, c.Diff.AddBg}, "deleted line": {c.Fg, c.Diff.DeleteBg}, "added mark": {c.Diff.Add, c.Diff.AddBg}, "deleted mark": {c.Diff.Delete, c.Diff.DeleteBg}} {
				if ratio := contrastRatio(pair[0], pair[1]); ratio < minFgBgContrast {
					t.Errorf("%s: contrast %.2f", name, ratio)
				}
			}
			for name, line := range map[string]color.Color{"divider": c.Border, "window edge": c.PopupBorder} {
				if ratio := contrastRatio(line, c.Bg); ratio < 1.3 || ratio >= contrastRatio(c.Muted, c.Bg) {
					t.Errorf("%s: contrast %.2f beside quiet text %.2f", name, ratio, contrastRatio(c.Muted, c.Bg))
				}
			}
			signals := []struct {
				name string
				ink  color.Color
			}{{"accent", c.Accent}, {"link", c.Accent2}, {"git", c.StatusGit}, {"success", c.Success}, {"error", c.Error}, {"warning", c.Warning}}
			for i, a := range signals {
				for _, b := range signals[i+1:] {
					apart := math.Abs(hueOf(a.ink) - hueOf(b.ink))
					if min(apart, 360-apart) < 14 {
						t.Errorf("%s and %s have the same hue", a.name, b.name)
					}
				}
			}
		})
	}
}

func hueOf(c color.Color) float64 {
	r16, g16, b16, _ := c.RGBA()
	r, g, b := float64(r16), float64(g16), float64(b16)
	high, low := max(r, g, b), min(r, g, b)
	if high == low {
		return 0
	}
	switch high {
	case r:
		return math.Mod(60*(g-b)/(high-low)+360, 360)
	case g:
		return 60*(b-r)/(high-low) + 120
	}
	return 60*(r-g)/(high-low) + 240
}

// Every window has one fill in a theme, and it differs from the page and from
// the frame of the shell, so it needs no border.
func TestWindowsAndFrameStandApartFromThePage(t *testing.T) {
	for _, th := range AllPresets() {
		c := th.Colors
		if sameRGB(c.PopupBg, c.Bg) || sameRGB(c.FrameBg, c.Bg) || !sameRGB(th.Styles.DialogBg.GetBackground(), c.PopupBg) {
			t.Errorf("%s: page %v, window %v, frame %v", th.Name, c.Bg, c.PopupBg, c.FrameBg)
		}
		if sameRGB(c.Hover, c.PopupBg) || sameRGB(c.Hover, c.Bg) || sameRGB(c.Hover, c.Selection) {
			t.Errorf("%s: the pointer leaves no mark: %v", th.Name, c.Hover)
		}
	}
}

// A selected row or choice must stand out from the window that it is in.
func TestSelectionStandsOutFromWindowsInEveryPreset(t *testing.T) {
	for _, name := range AllPresetNames {
		c := FromPreset(name).Colors
		for where, fill := range map[string]color.Color{"window": c.PopupBg, "page": c.Bg} {
			r, g, b, _ := c.Selection.RGBA()
			fr, fg, fb, _ := fill.RGBA()
			distance := math.Hypot(math.Hypot(float64(r)-float64(fr), float64(g)-float64(fg)), float64(b)-float64(fb)) / 0x101
			if distance < 33 {
				t.Errorf("%s: the selection is %.0f from the %s", name, distance, where)
			}
		}
	}
}

// Dusk reduces the brightest sustained ink while preserving the contrast
// floors for every preset. High contrast stays available at the other end.
func TestDuskSoftensBodySyntaxAndSelection(t *testing.T) {
	c := FromPreset("dusk").Colors
	dark := DefaultDark().Colors
	if ratio := contrastRatio(c.Fg, c.Bg); ratio < 7 || ratio >= contrastRatio(dark.Fg, dark.Bg) {
		t.Fatalf("Dusk body contrast %.2f", ratio)
	}
	for _, ink := range []color.Color{c.Fg, c.Muted, c.TextSelectionFg, c.Code.Function, c.Code.Type, c.Code.Keyword, c.Code.Comment, c.Code.String, c.Code.Number, c.Code.Operator, c.Code.Property, c.Accent, c.Accent2, c.Diff.Add, c.Diff.Delete} {
		if relativeLuminance(ink) >= relativeLuminance(dark.Fg) {
			t.Fatalf("ink %v reaches Dark body brightness", ink)
		}
	}
	t.Logf("body contrast: Dusk %.2f Dark %.2f, Dusk selected text %.2f", contrastRatio(c.Fg, c.Bg), contrastRatio(dark.Fg, dark.Bg), contrastRatio(c.TextSelectionFg, c.TextSelection))
}
