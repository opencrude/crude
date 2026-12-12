package scene3d

import (
	"encoding/json"
	"image/color"
	"math"
	"testing"
)

func TestColorscaleInterpolation(t *testing.T) {
	scale := Colorscale{{0, color.RGBA{0, 0, 0, 255}}, {0.5, color.RGBA{200, 100, 0, 255}}, {1, color.RGBA{200, 100, 200, 255}}}
	cases := map[float64]color.RGBA{
		-1: {0, 0, 0, 255}, 0: {0, 0, 0, 255}, 0.25: {100, 50, 0, 255}, 0.5: {200, 100, 0, 255},
		0.75: {200, 100, 100, 255}, 1: {200, 100, 200, 255}, 2: {200, 100, 200, 255}, math.NaN(): {0, 0, 0, 255},
	}
	for at, want := range cases {
		if got := scale.At(at); got != want {
			t.Fatalf("At(%v) = %v, want %v", at, got, want)
		}
	}
	if got := scale.Reversed().At(0.25); got != (color.RGBA{200, 100, 100, 255}) {
		t.Fatalf("reversed %v", got)
	}
	if got := scale.Map(15, 10, 20); got != scale.At(.5) {
		t.Fatal("Map does not normalize")
	}
}

func TestEveryNamedColorscaleIsValid(t *testing.T) {
	for _, name := range []string{"Viridis", "Plasma", "Inferno", "Magma", "Cividis", "Jet", "Hot", "Blues", "Reds", "Greens",
		"Greys", "RdBu", "Portland", "Electric", "Earth", "Bluered", "YlOrRd", "YlGnBu", "viridis_r"} {
		scale, ok := NamedColorscale(name)
		if !ok || len(scale) < 2 || scale[0].Pos != 0 || scale[len(scale)-1].Pos != 1 {
			t.Fatalf("%s: %v", name, scale)
		}
		for i := 1; i < len(scale); i++ {
			if scale[i].Pos < scale[i-1].Pos || scale[i].Color.A != 255 {
				t.Fatalf("%s is not sorted or not opaque", name)
			}
		}
	}
	v, _ := NamedColorscale("viridis")
	r, _ := NamedColorscale("Viridis_r")
	if v.At(0) != r.At(1) {
		t.Fatal("_r does not reverse")
	}
	if _, ok := NamedColorscale("nope"); ok {
		t.Fatal("unknown name accepted")
	}
}

func TestExplicitColorscaleAndColors(t *testing.T) {
	scale := parseColorscale(json.RawMessage(`[[0,"rgb(0,0,0)"],[1,"rgba(255, 0, 0, 0.5)"]]`), nil)
	if len(scale) != 2 || scale.At(1) != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("explicit scale %v", scale)
	}
	if parseColorscale(json.RawMessage(`[[1,"red"],[0,"blue"]]`), nil) != nil {
		t.Fatal("unsorted scale accepted")
	}
	for in, want := range map[string]color.RGBA{
		"#abc": {0xaa, 0xbb, 0xcc, 255}, "#A1B2C3": {0xa1, 0xb2, 0xc3, 255}, "#a1b2c3ff": {0xa1, 0xb2, 0xc3, 255},
		"rgb(1, 2, 3)": {1, 2, 3, 255}, "RGBA(10,20,30,0.1)": {10, 20, 30, 255}, "rgb(100%, 0%, 50%)": {255, 0, 128, 255},
		" SteelBlue ": {0x46, 0x82, 0xb4, 255},
	} {
		if got, ok := ParseColor(in); !ok || got != want {
			t.Fatalf("ParseColor(%q) = %v, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "#12", "#gggggg", "rgb(1,2)", "hsl(1,2,3)", "notacolor", "rgb(a,b,c)"} {
		if _, ok := ParseColor(bad); ok {
			t.Fatalf("ParseColor(%q) accepted", bad)
		}
	}
}
