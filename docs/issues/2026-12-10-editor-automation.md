# Editor templates, Emmet and automatic closing

> Status: IN PROGRESS — local automation is implemented. Full release
> acceptance is still open.

## Outcome

Type a template prefix and press Tab to expand it, move between fields, and
undo the insertion in one step. In a markup context, `!` + Tab expands the
upstream Emmet boilerplate; `ul>li*3` expands dynamically. Typing `>` on a
valid unmatched start tag inserts its close and keeps the caret between the
tags. Typing a pair opener over a selection surrounds it when its profile
says to do so. None of these actions needs a model or a language server.

Ship this as one end-to-end editor change: import and verify the source
packages, load them, route input, apply edits and test the installed product.
A boilerplate-only snippet, a tag demo or a partial import is not completion.
Coverage means all declared behavior of the admitted versions, not arbitrary
editor plugins or markup syntax in every programming language.

## Architecture

| Producer | What Crude ships and owns |
|---|---|
| Live templates | Pin the [VS Code snippet format](https://code.visualstudio.com/docs/editing/userdefinedsnippets) and a reviewed [friendly-snippets](https://github.com/rafamadriz/friendly-snippets) snapshot. Compile their data at build time. Extend `text/snippet/` and the existing field editor for variables, defaults, conditional and regex transforms, choices, nested fields, mirrors, scopes, include/exclude and file-template actions. Do not execute extension scripts. |
| Emmet | Bundle the upstream [`emmet`](https://github.com/emmetio/emmet) package and its locked dependencies into one JS asset with build-only esbuild. Embed the asset in Crude and run it in a private, lazily started Goja worker. Reuse Emmet's extraction, expansion, wrapping, profiles and numbered output fields. No Node installation, runtime download, Rust port or public Goja plugin API. |
| Pairs and tags | Import the declarative [VS Code pair and surround rules](https://code.visualstudio.com/api/language-extensions/language-configuration-guide) into the catalog. Derive reviewed tag facts and fixtures from [nvim-ts-autotag](https://github.com/windwp/nvim-ts-autotag); do not run the Lua plugin. Compile the rules against the pinned Tree-sitter grammars. Use one generic consumer for closing, slash completion and linked tag names. An admitted embedded-language profile needs actual syntax coverage, not just a filename alias. |

Each producer receives a bounded, immutable view of the exact source and
selection. It returns a checked edit plan: original-coordinate byte ranges
and replacements, final selections, and editable or linked fields. Reuse the
completion and snippet insertion path, the existing sparse document edit
transaction and author Undo. Do not add a second document writer, widget
stack, per-language branch, or fake LSP server for local expansions. Keep
actual server completions and negotiated linked editing in their existing
owner; only one producer can apply a closing or linked edit for one event.
Resolve declared variables from the approved editor context, once per
expansion. Clipboard variables use the existing clipboard route. Do not
give the producer access to the shell, filesystem, network or credentials.

Register exact triggers and allowed scopes in data. Respect explicitly
selected completions and active snippet fields; otherwise an eligible
expansion consumes Tab once, and no eligible expansion preserves the existing
behavior. Provide **Expand Abbreviation** and **Insert Snippet** through the
existing command and completion surfaces. `!` does not expand automatically
in a string, comment or unrelated language. `>` does not close comparisons,
void elements, self-closing tags or tags with a matching close already in
place. Enter between a pair uses the existing indentation owner. A stale
result after typing, switching views, or a peer edit cannot change the file.
One expansion, pair insertion or mirrored edit is one Undo step.

## Release and performance gates

- Pin source revisions, dependency hashes, licenses, and the format and
  capability inventory. Run a strict importer on **every** declared entry.
  Fail on unsupported behavior, unrepresentable fields, unknown semantic
  keys or queries that cannot compile against the pinned grammar. Report
  package, file, entry and missing operation. No skipped entries or partial
  install. Reject the entire incompatible update and keep the last verified
  bundle. Do not execute workspace scripts to make a package pass.
- Make the check mandatory for candidate updates and release packaging.
  Verify pinned assets and generated data offline in ordinary builds.
  In CI compare against upstream reference implementations and fixtures:
  output bytes, replaced ranges, fields and later Tab/mirror behavior. Test
  each declared behavior, exercise real editor input and Undo, and inject
  an unsupported feature to demonstrate that packaging stops.
- Index precompiled rules by trigger and active scope. No whole-catalog scan,
  JS evaluation, native parse, or wait for I/O on the UI goroutine. Cache
  Emmet's resolved configuration and stylesheet index by exact profile
  generation, with finite retention; retire idle workers. Bound input,
  nesting, repetitions, result bytes and execution. Goja's interrupt is not
  a hard heap or host-call limit: do not expose host I/O or third-party JS,
  and prove that large input is refused before unbounded work.
- Compare ordinary key-to-paint and trigger-to-visible-edit separately in
  constrained runs on the development machine. Record the CPU cap, core count,
  startup, memory and allocations. Cover cold and warm runs, large files,
  rapid input, Unicode/CRLF, linked views, peer edits, and native 80×24 and
  160×40. Dropping expansions or delaying typing does not pass. These runs
  do not replace the [v1 reference machine gate](../plans/stable-v1.md#gate-1-smooth-on-a-weak-machine).

## Goja evidence and remaining work

The standalone Windows amd64 probe bundled `emmet@2.4.11` with
`esbuild@0.28.2` and Goja `v0.0.0-20261209232028-59046cd90c27`. It compared
22 abbreviations across HTML, XML, JSX, Pug, Haml, CSS, SCSS and Stylus, each
in plain and numbered-field modes, against Node running the pinned upstream
package. Three fresh runs on 2026-12-10 matched **44/44** outputs exactly,
including `!`, markup nesting and repetition, CSS expansion and tab stops.
The fast variant uses upstream `resolveConfig`, `markup` and `stylesheet`,
reusing the upstream stylesheet cache per resolved syntax and output profile.
To repeat the comparison, expand the cases below with the same syntax and
type in both engines, once with defaults and once with `output.field`
returning a numbered placeholder. Compare the resulting strings byte for
byte. Restart the probe between trials.

| Syntax | Inputs |
|---|---|
| HTML | `!`, `html:5`, `ul>li.item$*3`, `(header>nav)+main+footer`, `input:email`, `a:link`, `ul>li{Item $@-}*3`, `img[src=logo.png alt=Logo]`, `div#page>p{café}` |
| XML, JSX, Pug and Haml | XML: `root>item[id=x]`; JSX: `div.app>label[for=email]+input:email`, `MyComponent>span{Hello}`; Pug: `ul>li.item$*3`; Haml: `nav>ul>li*2` |
| CSS, SCSS and Stylus | CSS: `m10-20`, `df`, `bd1-s#f.5`, `w100p`, `@m`, `@kf`; SCSS: `m0-a`; Stylus: `p10` |

The stripped probe grew by 8.26 MiB (including a roughly 74 KiB JS bundle).
The warm p95 was 3.74–3.90 ms on this machine, with about 11.6 MiB extra live
Go heap after caching the tested profiles. JS compilation took 10.1–16.1 ms
per fresh process, before worker initialization and the first call. These are
isolated probe measurements, not Crude startup, UI latency, process RSS or a
weak-machine pass. The tested Goja pin requires `golang.org/x/text v0.43.0`
and `regexp2/v2`; audit dependency changes, including bidi, smart editing and
encoding acceptance, before changing the product module.

The embedded implementation initially hit the 150 ms execution limit while
building the first stylesheet index under the race detector. Packaging now
uses the pinned Emmet parser to build the shared CSS, SCSS and Less index.
The same seven-iteration cold stylesheet benchmark on Windows, repeated
three times, went from 52.9–59.8 ms and 6.09–6.71 MB allocated per operation
to 9.9–12.2 ms and 5.02 MB. Eight race-enabled repetitions of the Emmet
regressions passed without increasing the execution limit. This measures the
embedded worker, not input-to-paint or weak-machine performance.

The embedded data test expands every one of the 6,343 pinned template
definitions. Native grammar tests check tag rules against the linked grammars.
The editor paths share the completion edit, snippet navigation and Undo owners.
The picker uses language indexes instead of scanning the complete corpus.
The warmed Go picker-row benchmark went from 154–161 µs to 8.5–8.7 µs on
Windows in three runs, with the same allocations. The scope test checks that
the picker keeps every applicable entry in order, without duplicates.
Rapid-input tests confirm that typing and paste preserve an ordinary Tab
before the next edit, and that moving the caret prevents the old lookup from
editing at either position.
The built Windows shell expanded `!` at 160×40, moved fields and undid the
expansion. At 50×22, it opened the snippet picker and wrapped selected text in
the source-relative prompt without a language server. At 80×24, typing `>`
closed a tag, kept the caret between the tags and undid in one step. The
connected picker test checks shared text and author Undo in two shells; the
editor recovery suite checks private draft recovery after shutdown. These
are development-binary and connected test results, not installed-release
or weak-machine evidence.

The connected Windows editor ran three fresh trials at each of 80×24 and
160×40. The test process was limited to two logical CPUs with processor
affinity and `GOMAXPROCS=2`. It checked 20 ordinary keys and seven expansions
per trial, with exact Undo against the original Unicode/CRLF document. The
large-file trial used 440,032 bytes and waited for exact shared syntax before
timing expansion. Before that syntax is available, a large file takes plain
Tab rather than making an edit in unverified source.

| Grid and file | Attach and open to first composition | Ordinary key p95 | First expansion | Median warm expansion | Sampled peak working set |
|---|---:|---:|---:|---:|---:|
| 80×24, 208 bytes | 189–223 ms | 1.52–2.54 ms | 26–35 ms | 5.9–6.5 ms | 70.6–71.7 MiB |
| 160×40, 440,032 bytes | 253–303 ms | 7.76–7.89 ms | 41–46 ms | 25–28 ms | 98.0–99.3 MiB |

CPU samples accounted for 1.28–1.42 s and 2.34–2.53 s respectively. The
ordinary keys, expansions, Undo, and shared source updates together allocated
28.2–28.4 MB and 277.2–277.5 MB respectively. The measured outcome is a
composited frame in a connected test shell, not physical terminal scanout or
startup of a packaged executable.

The packaging compiler rejects a candidate with an unknown transform or
template key and identifies the file and entry. The release builder runs the
embedded asset tests even in instant mode. Archive tests also verify the
upstream licenses.
Close this issue only after the installed journey, installed recovery and
constrained development-machine measurements. Then remove the open issue and
obsolete plan text. The T450-class check remains a stable v1 requirement.
The [editor reference](../reference/editor.md) records the current behavior.
