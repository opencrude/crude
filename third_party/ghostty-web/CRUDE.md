# ghostty-web (vendored bundle)

Upstream: https://github.com/coder/ghostty-web, npm package `ghostty-web`.
Base version: 0.4.0. The browser client of `crude` draws its terminal with
this bundle, which runs Ghostty's VT parser as WebAssembly.

Files, copied from the npm package's `dist/` folder:

- `ghostty-web.js`: the ES module. It carries `ghostty-vt.wasm` inline as a
  `data:` URL, so the page loads no other file for the terminal.
  Upstream SHA-256
  `078b3fe37e4ef469d3f3d7772ee263070f8613e5a6f5ff305c85778907f45e72`; see
  **Local changes**.
- `__vite-browser-external-2447137e.js`: the empty module that the bundle
  imports before it loads its WebAssembly. Serving it keeps that import from
  failing with a 404.
- `LICENSE`: the MIT license of the package.

## Local changes

- `measureFont` rounds the cell width and height up to whole device pixels
  instead of whole CSS pixels. On a phone (device pixel ratio 2.75) a
  9-pixel cell started at fractions of a device pixel, so the backgrounds
  of neighboring cells left thin seams and a highlighted row looked like a
  grid. `lineGap` adds room between rows, as a part of the font size, and
  keeps the text in the middle of its row. The page uses it on a phone.
- `renderLine` and `drawShape` draw block elements, box drawing, half
  circles (U+25D6, U+25D7) and Crude's rounded-corner pieces
  (U+10F000-U+10F003) as exact shapes on whole device pixels, and the knob
  of a phone switch (U+10F004, U+10F005) as a circle over its track, as native
  Ghostty does; font glyphs leave seams between cells and rows. A glyph
  followed by a large icon mark (U+10F010-U+10F01F) is not drawn: the page
  draws it large (`paintIcon` in `crude.js`), and the mark draws nothing.
  A badge mark after a large icon (U+10F020-U+10F0FF) draws nothing either;
  the page draws the badge on the icon.
  A Kitty image placeholder (U+10EEEE) draws nothing either: the page
  paints the picture there, and the placeholder's row and column marks
  would show as boxes and accents around it. `renderLineText` skips these
  cells before glyph lookup. Their backgrounds still draw in runs. The
  image layer borrows `renderer.frame` (the viewport and changed rows) and
  the short-lived `getGrapheme` view, avoiding a second viewport read and
  a copy for every cell. Other callers still get an owned array.
- `devicePixels` rounds the canvas size to whole device pixels, both where
  `resize` sets it and where `render` checks it. On a phone the product of
  cells, cell size and device pixel ratio is a fraction such as
  1974.0000000000002, which never equals the canvas size, so `render`
  resized the canvas and drew every row on every animation frame.
- A drawn frame costs what changed. `render` reads the screen once for a
  frame (`getLine` reads all of it for every row) and draws the cursor's row
  again only when the cursor moved, blinked or appeared (upstream draws it on
  every frame while blinking is on). `renderLine` fills one rectangle for a
  run of cells with one background (`cellBackground` replaces
  `renderCellBackground`), and `renderCellText` skips blank cells and sets
  the font only when it changes. On a phone a full frame took 25 to 30 ms
  before, which made every slide and scroll jerk.
- `drawPills` draws a one-row pill (`◖`, cells on its color, `◗`) as one shape
  centred on the capitals (`metrics.pillShift`), and a switch's knob with it.
  A row's own box leaves room for descenders, so the text looked too high.
- Text can stand between two rows. A lead mark (U+10F100 + n, U+10F200 + n)
  moves the text of the next n cells a quarter of a row up or down (`leadOf`),
  and U+10F300 + n half a row down.
  So `render` draws every background before every text, and draws the row
  beside a moved text with it (`rowLeads`); `renderLine` is now
  `renderLineBackground` and `renderLineText`, and the cursor's rows join the
  rows of the frame.
- `setCover` skips text entirely behind the touch-scroll strip. It keeps
  margins for wide glyphs, rows beside the clip and controls in holes. It
  redraws the full terminal before changing or removing the cover. A new
  terminal or grid size discards the cover and forces a complete frame.
- `render` returns whether it drew a row, and the render loop then fires
  `onRender`. Upstream declares the event but never fires it; the page's
  image layer repaints through it. `drawnRows` is how many rows it drew, so
  that a flick knows when the content stopped.
- Ctrl+Alt with a letter is a shortcut. Upstream takes every Ctrl+Alt key for
  AltGr and types its letter, so Ctrl+Alt+F in Crude wrote an "f"
  (`isPrintableCharacter`). AltGr itself still types its sign. A letter that
  Option changes on a Mac is encoded by its key (`handleKeyDown`).
- A key without `KeyboardEvent.code` is named by its `key` (`codeOf`).
  Upstream maps only `code`, which a phone keyboard leaves empty, so its
  arrows, Esc, Tab and Ctrl chords did nothing.
- Alt sends Escape before the key, as Ghostty does by default. The bundle
  left this option off, so Alt+F typed an "f".

Reapply these after an update.

The bundle has no Kitty graphics support; the browser client draws
Kitty images over the terminal itself
([browser shell](../../docs/reference/browser-shell.md)).

## Rebuilding the embedded VT

The 0.4.0 WASM parser expects OS-zeroed pages. On WebAssembly only a new
page is zeroed, not a reused allocation. After a resize that can put text
on an empty terminal, including the primary screen behind Crude. The
[page initialization backport](page-init.patch) follows `initPages` and
`createPageExt` in Ghostty's `src/terminal/PageList.zig` at the native pin
`d2c70a8c7b9b6893c13640c02d7b6f9a1624f3f0`. It initializes new page buffers,
not the visible screen or the scrollback. No change to the terminal protocol,
width calibration or JS renderer is needed.

To reproduce, use Zig 0.15.2 and LF sources in a disposable directory:

1. Take Ghostty `5714ed07a1012573261b7b7e3ed2add9c1504496` (the submodule of
   `coder/ghostty-web` `9e4e126d89ac3537d2b2ebec075849851566de9f`). Apply that
   release's `patches/ghostty-wasm-api.patch` (SHA-256
   `ae5b1b034143885e130e5b795209c5bb52ce5987a62240bab1ac5ff4f99f430a`).
2. For a VT-only build without desktop shader dependencies, keep `build.zig`
   through `const config = try buildpkg.Config.init(b, appVersion);` and
   replace the rest with the same upstream VT build steps:

   ```zig
       const deps = try buildpkg.SharedDeps.init(b, &config);
       const mod = try buildpkg.GhosttyZig.init(b, &config, &deps);
       const vt = try buildpkg.GhosttyLibVt.initWasm(b, &mod);
       vt.install(b.step("lib-vt", "Build libghostty-vt"));
   }
   ```

3. For Windows only, the two build-time generators in `src/unicode/`,
   `props_uucode.zig` and `symbols_uucode.zig`, write to a pipe. Replace
   `try stdout.end();` with `try stdout.interface.flush();` in each. The
   pipe cannot be truncated. This does not change the lookup tables.
4. Run `zig build lib-vt -Dtarget=wasm32-freestanding -Doptimize=ReleaseSmall
   -Demit-themes=false` before and after `git apply` of `page-init.patch`.
   Verify `zig-out/bin/ghostty-vt.wasm` with SHA-256. Replace only the base64
   payload of the single `data:application/wasm;base64,` URL with the fixed
   bytes. Do not copy upstream's JS over Crude's changes.

- Original VT: `d6f0326f1874ad2ce9f289e3a4a0c5f3507d4cb38d8747e4b287def470a0c60a`.
- With the backport: `466b669ea4539dff14988db36d1f7ac59b24ac817d63e364cf308b90934a851a`.

## Update

1. `npm pack ghostty-web@<version>` in an empty folder and unpack it.
2. Copy `package/dist/ghostty-web.js`, the `__vite-browser-external-*.js`
   stub it imports and `package/LICENSE` here. If the stub name changed,
   update `tools/webbuild`.
3. Check that the new VT initializes reused pages on WASM. Keep the
   backport until the upstream VT covers both allocation sites.
4. Record the version and the new SHA-256 above, then run `make build` and
   `make test-browser`, which runs the browser client with this bundle.
