package lspclient

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"crude/types/insight"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// Every Hover.contents shape LSP 3.17 allows, plus answers that must not
// reach the editor.
func TestParseHoverAcceptsEveryContentShape(t *testing.T) {
	r := &insight.LSPNavigationRange{Start: insight.LSPNavigationPosition{Line: 2, Character: 4}, End: insight.LSPNavigationPosition{Line: 2, Character: 9}}
	cases := []struct {
		name string
		raw  string
		want insight.LSPHover
		err  bool
	}{
		{"markdown markup", `{"contents":{"kind":"markdown","value":"**Bold** doc"},"range":{"start":{"line":2,"character":4},"end":{"line":2,"character":9}}}`,
			insight.LSPHover{Text: "**Bold** doc", Markdown: true, Range: r}, false},
		{"plain markup stays literal", `{"contents":{"kind":"plaintext","value":"a*b*c"}}`, insight.LSPHover{Text: "a*b*c"}, false},
		{"marked string", `{"contents":"*doc*"}`, insight.LSPHover{Text: "*doc*", Markdown: true}, false},
		{"language block", `{"contents":{"language":"go","value":"func f() string { return \"` + "```" + `\" }"}}`,
			insight.LSPHover{Text: "````go\nfunc f() string { return \"```\" }\n````", Markdown: true}, false},
		{"marked string array", `{"contents":[{"language":"python","value":"def f()"},"","Returns f."]}`,
			insight.LSPHover{Text: "```python\ndef f()\n```\n\nReturns f.", Markdown: true}, false},
		{"null", `null`, insight.LSPHover{}, false},
		{"empty contents", `{"contents":{"kind":"markdown","value":"  "}}`, insight.LSPHover{}, false},
		{"reversed range is dropped", `{"contents":"doc","range":{"start":{"line":3,"character":0},"end":{"line":2,"character":0}}}`,
			insight.LSPHover{Text: "doc", Markdown: true}, false},
		{"unknown markup kind", `{"contents":{"kind":"html","value":"<b>x</b>"}}`, insight.LSPHover{}, true},
		{"malformed", `{"contents":[1]}`, insight.LSPHover{}, true},
		{"oversized", `{"contents":"` + strings.Repeat("x", maxHoverBytes) + `"}`, insight.LSPHover{}, true},
		{"invalid UTF-8", "{\"contents\":\"\xff\"}", insight.LSPHover{}, true},
	}
	for _, c := range cases {
		got, err := parseHover(json.RawMessage(c.raw))
		if c.err != errors.Is(err, errHoverResult) || err != nil && !c.err {
			t.Fatalf("%s: error %v, want error %t", c.name, err, c.err)
		}
		if got.Text != c.want.Text || got.Markdown != c.want.Markdown || (got.Range == nil) != (c.want.Range == nil) ||
			got.Range != nil && *got.Range != *c.want.Range {
			t.Fatalf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestHoverSupportFollowsTheAdvertisedProvider(t *testing.T) {
	for _, c := range []struct {
		provider *protocol.Or_ServerCapabilities_hoverProvider
		want     bool
	}{
		{nil, false},
		{&protocol.Or_ServerCapabilities_hoverProvider{}, false},
		{&protocol.Or_ServerCapabilities_hoverProvider{Value: false}, false},
		{&protocol.Or_ServerCapabilities_hoverProvider{Value: true}, true},
		{&protocol.Or_ServerCapabilities_hoverProvider{Value: protocol.HoverOptions{}}, true},
	} {
		if got := hoverSupported(c.provider); got != c.want {
			t.Fatalf("hoverSupported(%+v) = %t, want %t", c.provider, got, c.want)
		}
	}
}
