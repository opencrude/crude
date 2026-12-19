package qrcode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The golden codes come from an independent encoder (python-qrcode 8.0,
// level M, byte mode, mask fixed), so every module of every function
// pattern, codeword and format bit is checked.
func TestEncodeMatchesIndependentEncoder(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text    string   `json:"text"`
		Mask    int      `json:"mask"`
		Version int      `json:"version"`
		Rows    []string `json:"rows"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		c, err := encode([]byte(tc.Text), tc.Mask, false)
		if err != nil {
			t.Fatal(err)
		}
		if c.Version() != tc.Version || c.Size() != len(tc.Rows) {
			t.Fatalf("%.20q mask %d: version %d size %d, want %d %d", tc.Text, tc.Mask, c.Version(), c.Size(), tc.Version, len(tc.Rows))
		}
		for y, row := range tc.Rows {
			for x, want := range row {
				if c.Dark(x, y) != (want == '1') {
					t.Fatalf("%.20q mask %d: module %d,%d differs", tc.Text, tc.Mask, x, y)
				}
			}
		}
	}
}

func TestEncodeChoosesAMaskAndDrawsHalfBlocks(t *testing.T) {
	c, err := Encode("https://laptop.example.ts.net#pair=abcdefghijklmnopqrstuvwxyz234567")
	if err != nil {
		t.Fatal(err)
	}
	if c.Mask() < 0 || c.Mask() > 7 || c.Version() != 5 {
		t.Fatalf("mask %d version %d", c.Mask(), c.Version())
	}
	text := c.String(2)
	lines := strings.Split(text, "\n")
	if len(lines) != (c.Size()+4+1)/2 {
		t.Fatalf("%d lines for size %d", len(lines), c.Size())
	}
	for _, line := range lines {
		if n := len([]rune(line)); n != c.Size()+4 {
			t.Fatalf("line width %d", n)
		}
	}
	// The quiet zone is light: the first line is two light rows.
	if strings.Trim(lines[0], "█") != "" {
		t.Fatalf("quiet zone %q", lines[0])
	}
	if _, err := Encode(strings.Repeat("x", MaxBytes+1)); err == nil {
		t.Fatal("accepted text past the largest version")
	}
	if _, err := Encode(strings.Repeat("x", MaxBytes)); err != nil {
		t.Fatal(err)
	}
}

func FuzzEncode(f *testing.F) {
	f.Add("https://h.example#pair=abcdefghijklmnopqrstuvwxyz234567")
	f.Add("")
	f.Fuzz(func(t *testing.T, text string) {
		c, err := Encode(text)
		if len(text) > MaxBytes {
			if err == nil {
				t.Fatal("accepted long text")
			}
			return
		}
		if err != nil || c.Size() != c.Version()*4+17 {
			t.Fatalf("%v size %v", err, c)
		}
	})
}

func TestCompactUsesLevelLOnlyWhenItSavesRows(t *testing.T) {
	for i, n := range []int{17, 32, 53, 78, 106, 134, 154, 192, 213} {
		c, err := EncodeCompact(strings.Repeat("x", n))
		if err != nil || c.Version() != i+1 || c.format != 1 {
			t.Fatalf("%d bytes: expected %d-L, got %+v: %v", n, i+1, c, err)
		}
	}
	c, err := EncodeCompact(strings.Repeat("x", 60))
	if err != nil || c.Version() != 4 || c.format != 0 {
		t.Fatal("compact weakened a code that already fit")
	}
}
