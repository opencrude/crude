# Native Syntax Analysis

> Status: Current syntax integration. Bundled native grammars are
> scheduled from canonical documents and pushed to connected editors.
> General assembly, complete semantic ownership and full workflow/device acceptance
> remain open; Chroma still covers other lexical consumers.

## Ownership and boundary

`insight/syntax/` is a presentation-neutral library. A Session owns one native parser,
compiled highlight query and accepted tree/source revision. One worker must
serialize Parse and Close; callers never run native work on Update, Paint or
a workspace actor. Close is explicit and idempotent. This is analysis state,
not another canonical text, undo or save owner.

Parse accepts positive monotonically increasing revisions and UTF-8 source
within the shared document size limit. It copies source, edits a clone of the
old tree using exact byte/point coordinates, and commits only after successful
parse, query and context checks. Cancellation, stale revision, bad encoding,
limit failure and close cannot publish a partial result or replace the old
accepted base. Cancelled native parse state is reset before reuse.

Results have no C handles. Source spans partition the complete source,
including plain gaps, and use exclusive UTF-8 byte ranges. They contain
neither LSP columns nor terminal geometry. The consumer must fence document,
owner and revision before publication and perform grapheme/tab projection.
Grammar/runtime identity and the composed query digest identify syntax
provenance, not semantic project context or compiler correctness.

The immutable data identities are defined in `types/syntaxdata`, without a native
dependency. The engine exposes that same vocabulary; neutral wire clients can
consume results without linking a parser. `make test-lsp` guards pure-Go
contract/transport builds as well as the separate nested LSP lifetime suite.

## Canonical scheduling and connected editors

`livedoc.Service` retains text/history/save authority and owns one
`livedoc.InsightService` for derived views. Opening/committing/renaming/releasing a
document offers only its identity, path and revision. The worker obtains
immutable accepted bytes off-thread. Savepoint, focus, viewport and theme
changes do not reparse source. No source export or native work runs in the
document mutation path.

Each workspace has a conflating identity-token queue, one worker and at most
one reusable parser session. Two native preparation slots are shared across
workspaces in the core process. This is initial native admission, not a full
core-wide process/memory governor. Results are bounded to 65,536 spans per
document and a 16 MiB workspace projection budget; native heap/RSS and parser
retention need independent resource acceptance. Last-view release cancels and
reclaims source analysis; shutdown cancels waiting work and joins the worker.

Publication checks document identity, exact source revision/path, open-view
entry token, cancellation and service lifetime under the canonical lock.
`insight.DocumentInsight` has an independent version plus random service
generation so core restart cannot make old and new versions comparable.
Pending, current, unsupported, failed and limited are explicit; a nil result
never means no compiler errors. No native tree crosses the boundary.

`coreprotocol.TopicInsight` is independent from the acknowledged document
journal. A slow insight subscriber cannot hold up source edits, receipts or
other clients. Reconnect sends a complete latest derived snapshot, never a
text mutation. `core/shellport/remote` shares the exact open/attachment/workspace
token with its document subscription. Update rejects stale tokens and caches
only the newest pre-mount result; source may overtake syntax or vice versa.

Connected clean source uses only the canonical native result. Unacknowledged
private edits and read-only/standalone editor surfaces prepare syntax off-UI.
Private parsing never publishes canonical findings. Exact provisional ink may
remain after an edit receipt while shared analysis catches up; that display is
still labelled pending, never canonical semantic evidence. The same
grapheme/tab/theme projector handles all byte spans, and mapped decorations
preserve unchanged cells during replacement. Future canonical results cannot
cancel a different private draft or paint on its text.

The existing header/footer and status details expose Syntax shared, draft,
pending, lexical, limited or unavailable. These are syntax-source states,
not project-check counts. LSP diagnostics now publish through the shared,
source-qualified [Insight diagnostic store](editor.md#shared-diagnostic-facts).
Other semantic request families, complete project context and the general fact
graph remain open.

## Source structure for editor motion

The existing parse worker also projects named-node selection intervals and
matched delimiter endpoints. Ranges use exclusive source bytes; bracket endpoints
are sorted source offsets with reciprocal mates. Highlight/lexical classification
excludes strings and comments; crossing or unmatched delimiters do not become
matches. Chroma-backed surfaces use that same bounded endpoint builder with their
own full-document lexical spans. No parser runs during input or paint.

Each result is limited to 65,536 named ranges and 65,536 delimiter endpoints.
`StructureTruncated` reports the limit without erasing valid lexical coverage.
The workspace's unchanged 16 MiB result budget includes both arrays. Snapshots
clone them; codecs carry them as neutral values, without native handles.
Only an exact current source can drive selection or bracket motion. A private
parse may supply current draft structure; mapped old ink cannot. Paint looks up
the adjacent delimiter by binary search and projects two cells through normal
source geometry, not a document scan per frame.

## Bundled grammars

The [2026 Stack Overflow Developer Survey](https://survey.stackoverflow.co/2026/technology/data/languages)
All Respondents table sets the usage floor: every entry at or above 20%.
HTML and CSS have separate grammars; Bash covers the Bash/Shell baseline, not
every shell. The rest of the bundle covers platform development and common
open-source, build and configuration files:

| Coverage | Grammars |
|---|---|
| Survey floor | Bash, C, C++, C#, CSS, HTML, Java, JavaScript/JSX, PowerShell, Python, SQL, TypeScript/TSX |
| Apple and mobile | Objective-C, Swift, Kotlin, Dart |
| Systems, scripting and data | Go, Lua, PHP, R, Ruby, Rust, Zig |
| Build and configuration | CMake, Dockerfile, HCL, JSON/JSON with Comments, Make, Nix, TOML, XML, YAML |

This is 33 parser identities, including the separate TSX parser. The catalog
maps common file names and aliases to these identities. Objective-C requires
source evidence such as `#import` or `@interface` before it takes over a `.m`
or `.h` file. Otherwise those names still select MATLAB or C. Users can choose
Objective-C explicitly if the first 4 KiB do not identify the language. This
does not add an Objective-C++ grammar or SQL dialect-specific guarantees.

`go.mod` and `insight/syntax/registry.go` pin each grammar/scanner. The registry
is also the source of version identity and query composition. The query
provenance and licenses are in `insight/syntax/queries/NOTICE`; the HCL and
Kotlin queries are Crude's own. The Swift and Nix modules use pinned local
copies with Go binding fixes, not locally forked grammars. Dart uses the
Nielsenko grammar's official Go binding.

`TestGrammarIdentityMatchesModule` keeps the registry and `go.mod` aligned.
`TestGrammarsAreCurrent` compares the pin with the newest release or Go-ready
upstream ref named in the registry. A pin more than 14 days behind the latest
release fails the check. Compare the upstream highlight queries and re-run the
native corpus when updating a pin. See [keep the pins
current](code-intelligence-catalog.md#keep-the-pins-current).

TypeScript/TSX compose the JavaScript and TypeScript queries. C++ and
Objective-C compose the C query with their own. Later patterns win for an
identical span; nested captures override the enclosing capture, so an
embedded expression can mask a string. The binding evaluates text predicates.
Patterns with local-scope or editor-specific predicates do not apply unless
the binding evaluates those predicates.

### Places with other comment marks

`insight/syntax/places.go` finds the parts of a document that have other
comment marks than the document. The queries in `queries/places/` name them:
`@content` for a part from its first byte, `@place` for a part inside a node
and `@code` for a return to the language of the grammar. `#set!` names the
language or the two marks, and `parse` reads the part again with the grammar of
its language, for a script in a PHP page. `Result.Places` holds the innermost
part at each byte.

Some languages have no linked grammar, such as Vue, Svelte, Astro and Blade.
Their catalog field `places` names the grammar that reads their page
(`"markdown"` reads code fences), and `front_matter` names the language between
the first two `---` lines. Add a language with data, never with code.
`TestPlacesNameLinkedGrammarsAndKnownLanguages` checks each name, and
`TestToggleCommentTwiceGivesTheSourceBackInEveryLanguage` checks the marks of
every catalog language.

The editor's [language picker](editor.md#file-language) includes bundled
lexical highlighters independently of this native grammar registry. A
lexical choice does not fall back to the file name's native grammar.

This is not scope/type analysis, semantic tokens, cross-language injections,
automatic provider acquisition or universal language coverage. Unsupported
languages return an explicit unavailable result; the product retains existing
lexical support. Bundled grammar selection is separately reviewed native code,
not model-authored semantic behavior or executable data downloaded implicitly.
Parse errors/missing nodes remain syntax findings, not compiler diagnostics.
Problem output is bounded and reports truncation.

## Bounded native lifetime

Each call has a five-second maximum preparation context, chunked native input,
a query match budget, capture/output limits and cancellation callbacks. A parse
may also take 128 MiB and 128 bytes for each byte of its text (`ts.HeldBytes`
counts what the library allocates on the thread of the parse); normal sources
take 14 to 30. The library asks for these limits between steps only. The pinned
runtime therefore also limits the paths of one walk of the parse stack: 100 KB of
`%q(` as C source had no end inside one step and took all memory of the computer.
Highlight derivation is currently whole-document even when tree reuse is
incremental. No claim of constant-time edits or keystroke latency follows from
a parser benchmark. Native heap/RSS is separate from Go allocation accounting.

The pinned replacement in `third_party/go-tree-sitter/` fixes callback lifetime
defects in the official v0.25.0 Go binding. Its C runtime also backports
upstream `9ad096ef` to clear cancelled balancing on reset: the old reset freed
the finished tree but left the next parse trying to resume it, causing a native
assertion in the Linux editor/file-flow suite. The deterministic
`TestSyntaxResetAfterCancelledBalancing` cancels in balancing, resets and checks
the complete reparsed source without a timer.
Parser progress handles are released after all encoding variants; query
options occupy C-owned memory for the cursor lifetime; re-exec/Close releases
their Go handle and storage. Logger replacement/close releases its old handle,
and custom input buffers are freed. The regression observes actual callback
payload collection and invokes query callbacks after GC, not a proxy count.
Structural traversal uses `TreeCursor.NodeValue`, borrowing the same tree lifetime
without a Go heap object for each visited node; its allocation/identity regression
and the unchanged native-preparation gate cover that path.
See `third_party/go-tree-sitter/CRUDE.md`.

Do not remove the module replacement or substitute a runtime/grammar ABI
without the corpus, native-owner and platform gates. Go's race detector alone
does not prove C memory safety. The binding is not a scanner security sandbox.

### Bundle size

On Windows amd64, the same stripped syntax-only probe grew from 7.62 MiB
to 55.68 MiB when linked against the 33-parser bundle instead of the
original five parsers. The difference is 48.06 MiB, of which 46.04 MiB is
read-only executable data. This measures the linked bundle, not the
compressed download or the memory used for an open document. A session
creates only the parser and query for the selected language.

The table measures native allocation requests through Tree-sitter's allocator
on Windows amd64. Each row opens one session in a fresh process, parses a
valid source sample of about 96 KiB, and closes it. Samples repeat valid
constructs from the corpus; they do not model all projects. This excludes Go
allocations, mapped parser tables and allocations that bypass the runtime
allocator. The tracked balance returned to zero after each close.

| Grammar | Session setup (KiB) | Retained after parse (MiB) | Peak (MiB) |
|---|---:|---:|---:|
| Bash | 7.5 | 3.76 | 3.76 |
| C | 16.0 | 4.33 | 4.33 |
| C# | 19.8 | 3.87 | 5.12 |
| C++ | 16.3 | 4.35 | 4.44 |
| CMake | 27.9 | 5.71 | 5.72 |
| CSS | 10.2 | 2.18 | 2.18 |
| Dart | 27.1 | 5.37 | 5.37 |
| Dockerfile | 7.0 | 2.99 | 2.99 |
| HCL | 7.4 | 7.34 | 7.34 |
| HTML | 4.5 | 1.80 | 1.80 |
| Java | 11.9 | 2.65 | 2.66 |
| JSON | 4.5 | 2.68 | 2.68 |
| Kotlin | 10.9 | 3.62 | 5.77 |
| Lua | 14.5 | 2.68 | 2.68 |
| Make | 15.0 | 3.05 | 3.05 |
| Nix | 16.7 | 5.00 | 5.00 |
| Objective-C | 24.6 | 1.80 | 3.58 |
| PHP | 19.9 | 3.81 | 3.81 |
| PowerShell | 16.4 | 3.56 | 3.56 |
| R | 11.9 | 5.28 | 5.28 |
| Ruby | 13.9 | 7.23 | 7.23 |
| Rust | 18.3 | 3.32 | 3.32 |
| SQL | 32.0 | 4.14 | 16.43 |
| Swift | 24.4 | 5.32 | 6.44 |
| TOML | 5.8 | 3.93 | 3.94 |
| XML | 13.6 | 3.39 | 3.40 |
| YAML | 7.5 | 7.07 | 7.30 |
| Zig | 21.4 | 3.32 | 3.33 |

## Verification and release

`make test-syntax` runs the library corpus and the separate replacement-module
suite, which ordinary root `go test ./...` does not include. The expanded
corpus, binding tests and focused editor and shared-document tests passed on
Windows amd64 and Ubuntu WSL amd64. This is not native macOS acceptance.

The corpus checks independently expected colours and TypeScript arrow AST,
long offscreen context changes and undo, CRLF/Unicode, random malformed edits
against fresh parsing, cancellation/revision/input ownership, real Go/JavaScript
sources and fuzz seeds. `TestExpandedNativeSyntaxCorpus` checks exact roles,
source partition and structure for each added grammar, then compares a
cancelled and retried edit with a fresh parse and checks source restoration.
Allocation benchmarks are gated separately from typing and native RSS.
See [performance baselines](performance-baselines.md).

Release archives must include the embedded query notice from
`insight/syntax/queries/NOTICE` as well as the dependency licenses. Those query assets
are part of the original module and would be excluded by go-licenses'
original-module ignore rule. Archive tests verify exact notice bytes and reject
missing notices on both package formats.

Focused three-client wire/App journeys cover shared results, slow analysis ACK,
pending edits, author-specific undo/save and lifecycle fencing. The rendered
edit-and-save journey includes Rust. Windows Terminal captures at 160×40 and
80×24 check Rust and Objective-C colors, automatic language labels and live
edits. Linux captures at 160×40 and 80×24 exercise tree-open, typing and undo for
Go/Python with Syntax shared visible. The first capture targeted the tree filter
instead of an editor and is not accepted as editor evidence. All capture windows
and owned private cores were closed. These are not VM, remote or human calibration
passes, and screenshots do not establish a 16 ms latency tail.

The remaining product work and user-journey gates belong to
[autonomous intelligence](../plans/autonomous-code-intelligence.md) and
[workflow acceptance](../plans/ide-workflow-acceptance.md); the initial syntax
integration does not close those larger gates.
