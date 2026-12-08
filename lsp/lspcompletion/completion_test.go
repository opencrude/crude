package lspcompletion

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCompletionOriginalIdentityAndDocumentation(t *testing.T) {
	raw := []byte(`{"isIncomplete":true,"items":[{"label":"same","data":{"id":9007199254740993,"n":1.00},"documentation":"first docs"},{"label":"same","data":{"id":9007199254740995},"documentation":{"kind":"markdown","value":"second **docs**"}}]}`)
	got, err := Parse(raw)
	if err != nil || got.Null || !got.Incomplete || len(got.Items) != 2 {
		t.Fatal("literal standard completion list", got, err)
	}
	if got.Items[0].Documentation.Value != "first docs" || got.Items[0].Documentation.Kind != "plaintext" ||
		got.Items[1].Documentation.Value != "second **docs**" || got.Items[1].Documentation.Kind != "markdown" {
		t.Fatal("literal row documentation lost", got.Items)
	}
	if !bytes.Contains(got.Items[0].Original, []byte(`9007199254740993`)) ||
		!bytes.Contains(got.Items[0].Original, []byte(`1.00`)) {
		t.Fatal("opaque identity was decoded through a lossy numeric value")
	}
	original := bytes.Clone(got.Items[0].Original)
	for i := range raw {
		raw[i] = ' '
	}
	if !bytes.Equal(original, got.Items[0].Original) {
		t.Fatal("caller response mutation changed original item")
	}
	resolved := []byte(`{"documentation":{"kind":"plaintext","value":"selected first docs"},"data":{"n":1.00,"id":9007199254740993},"label":"same","detail":"selected detail"}`)
	doc, err := resolvedDocs(original, resolved)
	if err != nil || doc.Value != "selected first docs" || doc.Detail != "selected detail" ||
		!doc.HasDetail || !doc.HasDocumentation {
		t.Fatal("exact original item did not resolve its docs", doc, err)
	}
	if !bytes.Equal(original, got.Items[0].Original) {
		t.Fatal("documentation resolution mutated the insertion identity")
	}
}

func TestCompletionNullEmptyAndAbsentDocumentationRemainDistinct(t *testing.T) {
	null, err := Parse([]byte("null"))
	if err != nil || !null.Null || null.Incomplete || len(null.Items) != 0 {
		t.Fatal(null, err)
	}
	empty, err := Parse([]byte("[]"))
	if err != nil || empty.Null || len(empty.Items) != 0 {
		t.Fatal(empty, err)
	}
	got, err := Parse([]byte(`[{"label":"absent"},{"label":"empty","documentation":""}]`))
	if err != nil || len(got.Items) != 2 || got.Items[0].Documentation.HasDocumentation ||
		!got.Items[1].Documentation.HasDocumentation || got.Items[1].Documentation.Value != "" {
		t.Fatal("absence was restamped as observed empty documentation", got, err)
	}
}

func TestCompletionDocumentationResolveCannotChangeInsertionOrOpaqueIdentity(t *testing.T) {
	original := []byte(`{"label":"same","data":{"id":9007199254740993},"insertText":"${1:safe}$0","insertTextFormat":2,"detail":"before"}`)
	for name, resolved := range map[string]string{
		"different row": `{"label":"same","data":{"id":9007199254740995},"insertText":"${1:safe}$0","insertTextFormat":2}`,
		"insertion":     `{"label":"same","data":{"id":9007199254740993},"insertText":"unsafe","insertTextFormat":2}`,
		"missing":       `{"label":"same","data":{"id":9007199254740993},"insertTextFormat":2}`,
		"import":        `{"label":"same","data":{"id":9007199254740993},"insertText":"${1:safe}$0","insertTextFormat":2,"additionalTextEdits":null}`,
		"command":       `{"label":"same","data":{"id":9007199254740993},"insertText":"${1:safe}$0","insertTextFormat":2,"command":{"title":"run","command":"run"}}`,
		"null docs":     `{"label":"same","data":{"id":9007199254740993},"insertText":"${1:safe}$0","insertTextFormat":2,"documentation":null}`,
		"partial":       `{"documentation":"no original label or insertion identity"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if doc, err := resolvedDocs(original, []byte(resolved)); !errors.Is(err, ErrInvalid) || doc != (Documentation{}) {
				t.Fatal("unsupported resolve changed original completion authority", name, doc, err)
			}
		})
	}
	numeric := []byte(`{"label":"n","data":1.00}`)
	if _, err := resolvedDocs(numeric, []byte(`{"label":"n","data":1,"documentation":"same math is not same opaque token"}`)); !errors.Is(err, ErrInvalid) {
		t.Fatal("numeric-token identity was normalized away", err)
	}
}

// Resolve advertises an atomic refusal: every error path returns the zero
// Resolution. When a server adds documentation together with malformed
// additionalTextEdits, the documentation must not leak back through the
// error. The previous code returned the populated Resolution on this path.
func TestCompletionResolveRejectsMalformedAdditionalEditsAtomically(t *testing.T) {
	original := []byte(`{"label":"x","insertText":"y","detail":"d"}`)
	for name, resolved := range map[string]string{
		"newText without range": `{"label":"x","insertText":"y","documentation":"doc","additionalTextEdits":[{"newText":"z"}]}`,
		"range without newText": `{"label":"x","insertText":"y","documentation":"doc","additionalTextEdits":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}}}]}`,
		"three fields":          `{"label":"x","insertText":"y","documentation":"doc","additionalTextEdits":[{"newText":"z","range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"extra":1}]}`,
		"not an array":          `{"label":"x","insertText":"y","documentation":"doc","additionalTextEdits":{"newText":"z"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Resolve(original, []byte(resolved))
			if err == nil {
				t.Fatalf("malformed additional edits accepted: %+v", r)
			}
			if !reflect.DeepEqual(r, Resolution{}) {
				t.Fatalf("malformed resolve leaked partial Resolution: %+v (documentation=%+v)", r, r.Documentation)
			}
		})
	}
}

func TestCompletionOriginalJSONRefusesLossAndUnsupportedListDefaults(t *testing.T) {
	for _, raw := range []string{
		`[{"label":"x","label":"y"}]`,
		`[{"label":"x","data":{"same":1,"same":2}}]`,
		`[{"label":"x","data":"\ud800"}]`,
		`[{"label":"x","documentation":{"kind":"markdown","value":"\udc00"}}]`,
		`[{"label":1}]`, `[{"label":""}]`, `[null]`, `true`, `{"items":[]}`,
		`{"isIncomplete":null,"items":[]}`, `{"isIncomplete":false,"items":null}`,
		`{"isIncomplete":false,"items":[{"label":"x"}],"itemDefaults":{"unsupportedProperty":{}}}`,
		`[{"label":"x","documentation":{"kind":"html","value":"no"}}]`,
		`[{"label":"x","detail":null}]`, `[] null`,
		`[{"label":"x","filterText":null}]`, `[{"label":"x","sortText":{}}]`,
		`[{"label":"` + string([]byte{0xff}) + `"}]`,
		`[{"label":"x","data":` + strings.Repeat("[", MaxDepth+1) + "0" + strings.Repeat("]", MaxDepth+1) + `}]`,
		`[{"label":"x","documentation":"` + strings.Repeat("d", MaxStringBytes+1) + `"}]`,
	} {
		if result, err := Parse([]byte(raw)); !errors.Is(err, ErrInvalid) || len(result.Items) != 0 {
			t.Fatalf("malformed or unsupported evidence admitted: %.100q %v", raw, err)
		}
	}
	if _, err := Parse(bytes.Repeat([]byte(" "), MaxRawBytes+1)); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted overbound original response", err)
	}
}

// gopls answers an empty prefix in a large package with about 300 rows. The
// whole list used to be refused, so the user saw "Could not get completions."
func TestOverboundCompletionListKeepsTheBestRowsAndAsksAgain(t *testing.T) {
	var rows []string
	total := MaxItems + 46
	for i := range total {
		// Server order is not rank order: the best rows sit at the end.
		rank := total - 1 - i
		rows = append(rows, fmt.Sprintf(`{"label":"row%d","sortText":"%05d"}`, i, rank))
	}
	rows = append(rows, `{"label":"labelOnly"}`)
	for _, raw := range []string{
		"[" + strings.Join(rows, ",") + "]",
		`{"isIncomplete":false,"items":[` + strings.Join(rows, ",") + "]}",
	} {
		got, err := Parse([]byte(raw))
		if err != nil {
			t.Fatal("overbound completion list was refused:", err)
		}
		if len(got.Items) != MaxItems || !got.Incomplete {
			t.Fatalf("got %d rows, incomplete=%v; want the %d best rows and an incomplete list", len(got.Items), got.Incomplete, MaxItems)
		}
		for i, item := range got.Items {
			// Rows keep server order; only the worst-ranked rows are dropped.
			if want := fmt.Sprintf("row%d", total-MaxItems+i); item.Label != want {
				t.Fatalf("row %d = %q, want %q", i, item.Label, want)
			}
		}
	}
	bad := "[" + strings.Repeat(`{"label":"safe"},`, MaxItems) + `{"label":"x","sortText":1}]`
	if _, err := Parse([]byte(bad)); !errors.Is(err, ErrInvalid) {
		t.Fatal("overbound list with a malformed sortText was accepted", err)
	}
}

func TestCompletionFilterAndSortRetainProviderText(t *testing.T) {
	raw := []byte(`[{"label":"display(a)","filterText":"differentMatch","sortText":"0002"},{"label":"default"}]`)
	result, err := Parse(raw)
	if err != nil || len(result.Items) != 2 {
		t.Fatal(result, err)
	}
	if result.Items[0].FilterText != "differentMatch" || result.Items[0].SortText != "0002" ||
		result.Items[1].FilterText != "default" || result.Items[1].SortText != "default" {
		t.Fatal("provider match/ranking data or absent-field defaults changed", result.Items)
	}
}

func TestCompletionOpaqueStringEscapesAndSurrogatesStayExact(t *testing.T) {
	for _, raw := range []string{
		`[{"label":"valid","data":"\ud83d\ude00","documentation":"😀"}]`,
		`[{"label":"valid","data":"\\ud800","documentation":"a \"quote\" and \\\\ pair"}]`,
		`[{"label":"valid","data":{"x\"y":"\u0000"},"documentation":"escaped literal"}]`,
	} {
		result, err := Parse([]byte(raw))
		if err != nil || len(result.Items) != 1 {
			t.Fatal("valid escaped opaque identity was refused", raw, result, err)
		}
		doc, err := resolvedDocs(result.Items[0].Original, result.Items[0].Original)
		if err != nil || doc != result.Items[0].Documentation {
			t.Fatal("unchanged original documentation could not be observed", doc, err)
		}
	}
}

func FuzzCompletionOriginalAndDocumentationOnlyResolve(f *testing.F) {
	f.Add([]byte(`[{"label":"same","data":9007199254740993,"documentation":"literal docs"}]`),
		[]byte(`{"label":"same","data":9007199254740993,"detail":"resolved details"}`))
	f.Add([]byte(`{"isIncomplete":true,"items":[{"label":"x","insertText":"${1:x}$0","documentation":{"kind":"markdown","value":"**not executed**"}}]}`),
		[]byte(`{"label":"x","insertText":"${1:x}$0","documentation":"resolved"}`))
	f.Add([]byte(`[{"label":"\ud800","data":{"duplicate":1,"duplicate":2}}]`), []byte(`null`))
	f.Fuzz(func(t *testing.T, raw, resolved []byte) {
		result, err := Parse(raw)
		if err != nil {
			if len(result.Items) != 0 {
				t.Fatal("refused original retained an apparently usable row")
			}
			return
		}
		if len(result.Items) > MaxItems {
			t.Fatal("accepted overbound result")
		}
		for _, item := range result.Items {
			before := bytes.Clone(item.Original)
			same, err := resolvedDocs(item.Original, item.Original)
			if err != nil || same != item.Documentation {
				t.Fatal("accepted original does not satisfy its own resolve identity", err)
			}
			doc, err := resolvedDocs(item.Original, resolved)
			if err != nil && doc != (Documentation{}) {
				t.Fatal("refused resolve retained apparently usable documentation")
			}
			if !bytes.Equal(before, item.Original) {
				t.Fatal("resolve mutated the original insertion identity")
			}
		}
	})
}

func BenchmarkCompletionOriginalAndDocumentationOnlyResolve(b *testing.B) {
	original := []byte(`{"label":"same","data":{"opaque":9007199254740993},"insertText":"${1:value}$0","documentation":"` + strings.Repeat("bounded documentation ", 256) + `"}`)
	response := append(append([]byte("["), original...), ']')
	b.Run("original", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(response)))
		for b.Loop() {
			if _, err := Parse(response); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("resolve", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(original)))
		for b.Loop() {
			if _, err := resolvedDocs(original, original); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestCompletionCommitCharactersKeepItemPresenceAndRefuseMalformedLists(t *testing.T) {
	got, err := Parse([]byte(`[{"label":"own","commitCharacters":[".",";","."]},{"label":"none","commitCharacters":[]},{"label":"default"}]`))
	if err != nil || len(got.Items) != 3 {
		t.Fatal(got, err)
	}
	if !got.Items[0].HasCommitCharacters || strings.Join(got.Items[0].CommitCharacters, "") != ".;" {
		t.Fatal("item commit characters were not retained once each", got.Items[0])
	}
	if !got.Items[1].HasCommitCharacters || len(got.Items[1].CommitCharacters) != 0 || got.Items[2].HasCommitCharacters {
		t.Fatal("an explicit empty list must replace the provider default; absence must not")
	}
	for name, raw := range map[string]string{
		"null":         `[{"label":"x","commitCharacters":null}]`,
		"not an array": `[{"label":"x","commitCharacters":"."}]`,
		"two runes":    `[{"label":"x","commitCharacters":["=>"]}]`,
		"empty":        `[{"label":"x","commitCharacters":[""]}]`,
		"control":      `[{"label":"x","commitCharacters":["\n"]}]`,
	} {
		if _, err := Parse([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Fatal("malformed commit characters were accepted:", name, err)
		}
	}
	if _, err := CommitCharacters(strings.Split(strings.Repeat("a", MaxCommitCharacters+1), "")); !errors.Is(err, ErrInvalid) {
		t.Fatal("an unbounded provider default was accepted")
	}
}

func TestSharedCompletionDefaultsReachInsertionAndRetainData(t *testing.T) {
	raw := []byte(`{"items":[{"label":"print","textEditText":"print()"},{"label":"plain","insertTextFormat":1,"commitCharacters":[]}],"isIncomplete":false,"itemDefaults":{"editRange":{"start":{"line":0,"character":1},"end":{"line":0,"character":3}},"insertTextFormat":2,"commitCharacters":["."],"data":{"id":9007199254740993}}}`)
	list, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i, it := range list.Items {
		v, err := Insertion(it)
		if err != nil || v.TextEdit == nil || v.TextEdit.Col != 1 || v.TextEdit.EndCol != 3 || !bytes.Contains(it.Original, []byte("9007199254740993")) {
			t.Fatal(i, v, err)
		}
		if i == 0 && v.TextEdit.NewText != "print()" || i == 1 && (len(it.CommitCharacters) != 0 || v.TextEdit.NewText != "plain") {
			t.Fatal("default replaced explicit item value", it)
		}
	}
}

func resolvedDocs(original, resolved []byte) (Documentation, error) {
	r, err := Resolve(original, resolved)
	return r.Documentation, err
}
