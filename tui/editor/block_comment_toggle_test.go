package editor

import (
	"math/rand/v2"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"crude/insight/catalog"
)

var commentKey = tea.KeyPressMsg{Code: '/', Mod: tea.ModCtrl}

// settledEditor has read its source once, as an open file has.
func settledEditor(t *testing.T, name, content string) *Editor {
	t.Helper()
	e := opsEditor(t, name, content)
	settleSyntax(t, e)
	return e
}

const menuJSX = `export default function Menu({ dense }) {
  const state = 1;
  return (
    <SubMenu>
      <MenuItemLink
        to="/Activity"
        leftIcon={<ListIcon />}
        dense={dense}
      />
      <MenuItemLink
        to="/Traffic"
        state={{ _scrollToTop: true }}
        dense={dense}
      />
      {items.map((item) => {
        const name = item.name;
        return <Item name={name} />;
      })}
      Some words
    </SubMenu>
  );
}
`

const pageHTML = `<!doctype html>
<body>
  <p>Hello</p>
  <script>
    let a = 1;
    let b = 2;
  </script>
  <style>
    p { color: red; }
  </style>
</body>
`

// The marks depend on the place in the file. The first case is the report: "//"
// between two JSX tags is text on the page and breaks the code.
func TestToggleCommentUsesTheMarksOfThePlace(t *testing.T) {
	for _, tc := range []struct {
		name, file, source, from, to, want string // from and to are parts of the first and last line
	}{
		{"tag between JSX tags", "Menu.jsx", menuJSX, `<MenuItemLink
        to="/Traffic"`, "/>\n      {items", `      {/* <MenuItemLink
        to="/Traffic"
        state={{ _scrollToTop: true }}
        dense={dense}
      /> */}
`},
		{"the same in TypeScript", "Menu.tsx", menuJSX, `<MenuItemLink
        to="/Traffic"`, "/>\n      {items", "      {/* <MenuItemLink\n"},
		{"the same in a .js file", "Menu.js", menuJSX, "Some words", "Some words", "      {/* Some words */}\n"},
		{"attribute of a tag", "Menu.jsx", menuJSX, `to="/Traffic"`, `state={{`, "        // to=\"/Traffic\"\n        // state={{ _scrollToTop: true }}\n"},
		{"code in braces", "Menu.jsx", menuJSX, "const name", "const name", "        // const name = item.name;\n"},
		{"braces between tags", "Menu.jsx", menuJSX, "{items", "})}", "      {/* {items.map((item) => {\n        const name"},
		{"the first tag is an expression", "Menu.jsx", menuJSX, "<SubMenu>", "</SubMenu>", "    // <SubMenu>\n    //   <MenuItemLink\n"},
		{"code around the tags", "Menu.jsx", menuJSX, "const state", "const state", "  // const state = 1;\n"},
		{"page", "page.html", pageHTML, "<p>", "<p>", "  <!-- <p>Hello</p> -->\n"},
		{"script of a page", "page.html", pageHTML, "let a", "let b", "    // let a = 1;\n    // let b = 2;\n"},
		{"style of a page", "page.html", pageHTML, "p { color", "p { color", "    /* p { color: red; } */\n"},
		{"script element", "page.html", pageHTML, "<script>", "</script>", "  <!-- <script>\n    let a = 1;\n    let b = 2;\n  </script> -->\n"},
		{"Vue script", "App.vue", "<template>\n  <p>a</p>\n</template>\n<script setup lang=\"ts\">\nconst a = 1\n</script>\n", "const a", "const a", "// const a = 1\n"},
		{"Vue template", "App.vue", "<template>\n  <p>a</p>\n</template>\n<script setup>\nconst a = 1\n</script>\n", "<p>", "<p>", "  <!-- <p>a</p> -->\n"},
		{"Svelte style", "App.svelte", "<p>a</p>\n<style>\n  p { margin: 0 }\n</style>\n", "p { margin", "p { margin", "  /* p { margin: 0 } */\n"},
		{"Astro code", "page.astro", "---\nconst a = 1;\n---\n<p>{a}</p>\n", "const a", "const a", "// const a = 1;\n"},
		{"Astro page", "page.astro", "---\nconst a = 1;\n---\n<p>{a}</p>\n", "<p>", "<p>", "<!-- <p>{a}</p> -->\n"},
		{"PHP page", "page.php", "<h1>Hi</h1>\n<?php\n$a = 1;\n?>\n<script>\nlet b = 2;\n</script>\n", "<h1>", "<h1>", "<!-- <h1>Hi</h1> -->\n"},
		{"PHP code", "page.php", "<h1>Hi</h1>\n<?php\n$a = 1;\n?>\n<script>\nlet b = 2;\n</script>\n", "$a", "$a", "// $a = 1;\n"},
		{"script in a PHP page", "page.php", "<h1>Hi</h1>\n<?php\n$a = 1;\n?>\n<script>\nlet b = 2;\n</script>\n", "let b", "let b", "// let b = 2;\n"},
		{"Markdown text", "a.md", "---\ntitle: a\n---\nWords\n\n```python\nx = 1\n```\n", "Words", "Words", "<!-- Words -->\n"},
		{"Markdown code", "a.md", "---\ntitle: a\n---\nWords\n\n```python\nx = 1\n```\n", "x = 1", "x = 1", "# x = 1\n"},
		{"Markdown front matter", "a.md", "---\ntitle: a\n---\nWords\n\n```python\nx = 1\n```\n", "title", "title", "# title: a\n"},
		{"SCSS", "a.scss", "a {\n  color: red;\n}\n", "color", "color", "  // color: red;\n"},
		{"Go template", "a.gotmpl", "<p>{{ .Name }}</p>\n", "<p>", "<p>", "{{/* <p>{{ .Name }}</p> */}}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := settledEditor(t, tc.file, tc.source)
			first, last := strings.Index(tc.source, tc.from), strings.LastIndex(tc.source, tc.to)
			if first < 0 || last < first {
				t.Fatal("the source does not have these lines")
			}
			if a, b := e.buf.positionAtOffset(first), e.buf.positionAtOffset(last); a.Line == b.Line {
				e.SetCursorPosition(a.Line, a.Col)
			} else {
				selectRange(e, a.Line, a.Col, b.Line, b.Col+1)
			}
			press(e, commentKey)
			if !strings.Contains(e.Value(), "\n"+tc.want) && !strings.HasPrefix(e.Value(), tc.want) {
				t.Fatalf("the comment is wrong:\n%s\nwant:\n%s", e.Value(), tc.want)
			}
			// At once, before a new read of the source, and after one.
			press(e, commentKey)
			require.Equal(t, tc.source, e.Value(), "the second toggle did not give the source back")
			press(e, commentKey)
			settleSyntax(t, e)
			press(e, commentKey)
			require.Equal(t, tc.source, e.Value(), "the toggle after a new read did not give the source back")
		})
	}
}

// A caret in the middle of a comment of several lines removes that comment.
func TestToggleCommentRemovesTheCommentAroundTheCaret(t *testing.T) {
	for file, source := range map[string]string{
		"page.html": "<ul>\n  <!-- <li>\n    <b>a</b>\n  </li> -->\n</ul>\n",
		"Menu.jsx":  "a = (\n<ul>\n  {/* <li>\n    <b>a</b>\n  </li> */}\n</ul>\n);\n",
		"site.css":  "/* a {\n  <b>a</b>\n} */\n",
	} {
		e := settledEditor(t, file, source)
		at := e.buf.positionAtOffset(strings.Index(source, "<b>"))
		e.SetCursorPosition(at.Line, at.Col)
		press(e, commentKey)
		want := source
		for _, mark := range []string{"<!-- ", " -->", "{/* ", " */}", "/* ", " */"} {
			want = strings.ReplaceAll(want, mark, "")
		}
		require.Equal(t, want, e.Value(), file)
	}
}

// A key press before the first read of a page waits for it. A second one before
// that cancels the first, and an edit cancels both.
func TestToggleCommentWaitsForTheFirstRead(t *testing.T) {
	open := func() *Editor {
		e := opsEditor(t, "page.html", "<script>\nlet a;\n</script>")
		e.SetCursorPosition(1, 0)
		return e
	}
	read := func(e *Editor) {
		if command := e.SyntaxCommand(); command != nil {
			command().(SyntaxReadyMsg).Apply()
		}
	}
	e := open()
	press(e, commentKey)
	require.Equal(t, "<script>\nlet a;\n</script>", e.Value(), "the marks are not known")
	read(e)
	require.Equal(t, "<script>\n// let a;\n</script>", e.Value())
	e = open()
	press(e, commentKey)
	press(e, commentKey)
	read(e)
	require.Equal(t, "<script>\nlet a;\n</script>", e.Value())
	e = open()
	press(e, commentKey)
	typeChar(e, 'x')
	read(e)
	require.Equal(t, "<script>\nxlet a;\n</script>", e.Value())
}

func TestToggleBlockCommentKeepsCaretSelectionAndUndo(t *testing.T) {
	e := settledEditor(t, "page.html", "\t<p>hello</p>")
	e.SetCursorPosition(0, 7) // after "<p>" (the tab is four columns wide)
	press(e, commentKey)
	require.Equal(t, "\t<!-- <p>hello</p> -->", e.Value())
	require.Equal(t, 12, e.CursorCol(), "the caret stays on the same source character")
	press(e, commentKey)
	require.Equal(t, "\t<p>hello</p>", e.Value())
	require.Equal(t, 7, e.CursorCol())

	e = settledEditor(t, "page.html", "<!-- <a> -->\n<b>\n  ")
	selectRange(e, 0, 0, 2, 2)
	before := e.captureViewState()
	press(e, commentKey)
	require.Equal(t, "<!-- <!-\\- <a> --\\>\n<b> -->\n  ", e.Value(), "a comment inside must not end the new one")
	e.Undo()
	require.Equal(t, "<!-- <a> -->\n<b>\n  ", e.Value(), "one undo step")
	require.Equal(t, before, e.captureViewState())

	e = settledEditor(t, "site.css", "a{}")
	e.SetCursorPosition(0, 3)
	press(e, commentKey)
	require.Equal(t, "/* a{} */", e.Value())
	require.Equal(t, 6, e.CursorCol(), "the caret stays inside the comment")

	// Lines that each have a pair, from another editor.
	e = settledEditor(t, "page.html", "<!-- <a> -->\n\n<!--<b>-->")
	selectRange(e, 0, 0, 2, 5)
	press(e, commentKey)
	require.Equal(t, "<a>\n\n<b>", e.Value())

	e = settledEditor(t, "data.json", "{\"a\": 1}")
	if language, ok := e.CommentsHere(); ok || language != "JSON" {
		t.Fatalf("%s has comments", language)
	}
	press(e, commentKey)
	require.Equal(t, "{\"a\": 1}", e.Value())
}

func TestLineMarkOfLettersIsAWord(t *testing.T) {
	e := settledEditor(t, "a.bat", "REMOVE a\nrem b")
	press(e, commentKey)
	require.Equal(t, "REM REMOVE a\nrem b", e.Value())
	e.SetCursorPosition(1, 0)
	press(e, commentKey)
	require.Equal(t, "REM REMOVE a\nb", e.Value())
}

// Every language of the catalog gives the exact source back, also when the
// lines already have its comment marks, a part of one or a backslash.
func TestToggleCommentTwiceGivesTheSourceBackInEveryLanguage(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for _, language := range catalog.Current().Languages() {
		style := languageComments(language, true)
		if len(style.line) == 0 && style.pair.open == "" {
			continue
		}
		pieces := []string{"a", " ", "  ", "\t", "\n", `\`, "/", "*", "-", ">", "<", "!", "é"}
		for _, mark := range append([]string{style.pair.open, style.pair.close}, style.line...) {
			if mark != "" {
				pieces = append(pieces, mark, mark[:len(mark)-1], mark[1:])
			}
		}
		for range 60 {
			var text strings.Builder
			text.WriteString("x")
			for range random.IntN(14) {
				text.WriteString(pieces[random.IntN(len(pieces))])
			}
			source := text.String() + "y"
			e := opsEditor(t, "file", source)
			e.detected = detectedLanguage{catalog: catalog.Current(), buffer: e.buf, path: e.languagePath(), language: language}
			e.installPlaces(nil, nil)
			selectRange(e, 0, 0, e.LineCount()-1, e.lineVisualWidth(e.LineCount()-1))
			press(e, commentKey)
			if e.Value() == source {
				if len(style.pair.open) == 1 && strings.ContainsAny(source, style.pair.open+style.pair.close) {
					continue
				}
				t.Fatalf("%s: nothing happened to %q", language.ID, source)
			}
			commented := e.Value()
			press(e, commentKey)
			if e.Value() != source {
				t.Fatalf("%s: %q became %q and then %q", language.ID, source, commented, e.Value())
			}
		}
	}
}
