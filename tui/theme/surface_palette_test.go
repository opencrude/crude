package theme

import (
	"reflect"
	"testing"

	"crude/types/setting"
)

func TestPictureColorKeepsGraySurfacesNeutral(t *testing.T) {
	// Sixel's 0, 10, 50 and 100 percent levels are exact display values.
	for want, from := range map[string]string{"#000000": "#000000", "#1a1a1a": "#191919", "#808080": "#7f7f7f", "#ffffff": "#ffffff"} {
		if got := pictureColor(from); got != want || pictureColor(got) != got {
			t.Errorf("surface %s becomes %s, want stable %s", from, got, want)
		}
	}
}

func TestAutomaticSyntaxFollowsWindowColors(t *testing.T) {
	var app setting.App
	setting.ApplyAppDefaults(&app)
	for _, name := range []string{app.Editor.SyntaxTheme, setting.DefaultEditor().SyntaxTheme} {
		if name != setting.SyntaxThemeAuto {
			t.Fatalf("default syntax is %q, want automatic", name)
		}
		for _, base := range []*Theme{DefaultDark(), DefaultLight(), DefaultWarm()} {
			if got := SyntaxPalette(base, name); !reflect.DeepEqual(got.Colors.Code, base.Colors.Code) {
				t.Errorf("automatic syntax overrides %s", base.Name)
			}
		}
	}
}
