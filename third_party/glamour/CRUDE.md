# Glamour source tracing

Pinned from charm.land/glamour/v2 v2.0.0 (MIT; upstream LICENSE retained).
Only the ANSI renderer, style data and their internal dependencies are used.

Crude adds an optional SourceTrace hook at the existing token/code render
boundary. Goldmark owns Markdown parsing and container indentation; Glamour,
Chroma and Lip Gloss continue to own appearance, highlighting and wrapping.
The hook annotates a private in-process projection. These annotations are
consumed before native row painting and never reach a terminal. Default output
has no annotations. Margin/indent writers suspend source attribution while
writing synthetic spaces. Upstream tests and fixtures are retained.

The local delta adds `SourceTrace` to ANSI options; code-node extraction is
shared with the chat-wide copy command. Literal code no longer passes through
Markdown escape/entity rewriting. Inline code uses Goldmark's CommonMark text
normalization. Already-rendered link/table children keep their original ranges
instead of being interpreted a second time. Parsed block/cell boundaries retain
semantic separators. The source hook also lays out literal code before the enclosing boxes add
indentation. Those boxes wrap only prose; they never drop blanks from a
code line or rewrap a literal continuation. Unmapped upstream output does
not use this hook.

`Options.BalanceTableColumns` selects Lip Gloss's balanced wrapping for both
mapped and unmapped Markdown. The default upstream sizing stays unchanged.

Mapped chat tables additionally keep parsed cells in source order for copy
and pass RTL header order to Lip Gloss as a column permutation. A neutral
header takes the enclosing list or quote's direction, then LTR. Goldmark's
containers use the shared prose direction estimate, skipping tables and code.
A phrase takes precedence over a lone label; neutral containers inherit. Glamour measures marker
and rail widths at layout, reserves each item's marker width on continuation
rows, and annotates the outside prefix on every row of the container. Crude
places those prefixes at inline-start, independently from the contained
paragraph direction. It resolves marker text in its own bidi run, as in
[CSS Lists 3](https://drafts.csswg.org/css-lists-3/#marker-pseudo).

Heading decoration also stays outside the source paragraph. The pinned Lip
Gloss layout hooks mark final cell boxes and their wrapped text, before it
is joined with adjacent columns. Thematic breaks use the actual block width
as non-source decoration. Mapped padding writes one styled run of spaces
instead of formatting each column separately. Unmapped rendering retains
upstream output.

Inferred file-reference AutoLink nodes carry the private
`crude-source-reference` attribute. They use the normal link painter with their
literal destination, including inside tables, without a duplicate footer.
The optional LinkLabel hook supplies a display-only prefix and label before
layout. The hyperlink keeps its original target.
Authored web links and their table footers keep the upstream behavior.

Code blocks call chroma's `quick.Highlight` steps directly, with the lexer
lookup memoized by fence language (`codeLexer`). Chroma's `lexers.Get` globs
every file pattern twice for a name it does not know, such as the empty
language of an unlabeled fence, on each render. Analysis, fallback,
formatter, style and output are unchanged.

Upstream golden outputs for `code_block` and issues 107, 239, 257, 48 and 79
are calibrated to Crude's existing Chroma/Lip Gloss/xansi dependency graph.
Before updating these imported baselines, all 54 outputs were compared byte for
byte with **unmodified** Glamour v2.0.0 on that same graph using a Go source
overlay: there was no local output delta. The differences are upstream
formatter reset sequences and the shared width of the definition-list arrow,
not new wrap rules or relaxed assertions. The upstream issue corpus is included.

Issue 239 uses the text arrow U+1F836. With the Unicode width of one cell,
both definition rows need one more trailing padding cell to align with
the term rows. Their wording, style and indentation are unchanged.

The unmapped `block_quote` fixture previously padded an 80-cell box to 81.
Its baseline now omits only that trailing blank; both source lines, ink and
quote marker remain unchanged.

Run `go test -mod=readonly ./...` here, as `make test-ui-state` does. Go
tools load this directory as its own module. Keep its rendering dependencies
in sync with Crude, including the local Lip Gloss, Ultraviolet and x/ansi
replacements. The root build does not use this module's replacements or
run its tests. Keep golden-test dependencies here, not in the root module.

An image embedded as a `data:` URI renders as its description only, without
the payload or a hyperlink to it. Crude shows such images natively where the
reader supports them.

The `GOOS=js` build replaces `text/template` in `formatToken` with a plain
substitution of `{{.text}}`, the only field the bundled styles use. The
template package makes the linker keep every exported method, which made the
browser shell more than twice as large.
