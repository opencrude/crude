package bidi

import "testing"

func TestProseDirectionUsesWordContext(t *testing.T) {
	for _, tc := range []struct {
		text            string
		enclosing, want Direction
	}{
		{"LBank: قیمت خرید بالاتر است", Auto, RightToLeft},
		{"שלום: read the release notes", Auto, LeftToRight},
		{"API قیمت", RightToLeft, RightToLeft}, {"قیمت API", LeftToRight, LeftToRight},
		{"API", RightToLeft, RightToLeft}, {"API 12.5%", Auto, LeftToRight},
		{"API מחיר", Auto, LeftToRight}, {"מחיר API", Auto, RightToLeft},
		{"https://example.test/guide 12.34% מחיר", Auto, RightToLeft},
		{LRI + "one two " + RLI + "three" + PDI + " four" + PDI + " قیمت", Auto, RightToLeft},
		{"\u200eقیمت خرید بالاتر است", RightToLeft, LeftToRight}, {"\u200fUse English words", LeftToRight, RightToLeft},
		{"20% ۴۲ !", Auto, Auto},
	} {
		if got, _ := ProseDirection(tc.text, tc.enclosing); got != tc.want {
			t.Errorf("ProseDirection(%q, %v)=%v, want %v", tc.text, tc.enclosing, got, tc.want)
		}
	}
}
