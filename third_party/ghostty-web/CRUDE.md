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
  grid. Reapply this after an update.

The bundle has no Kitty graphics support; the browser client draws
Kitty images over the terminal itself
([browser shell](../../docs/reference/browser-shell.md)).

## Update

1. `npm pack ghostty-web@<version>` in an empty folder and unpack it.
2. Copy `package/dist/ghostty-web.js`, the `__vite-browser-external-*.js`
   stub it imports and `package/LICENSE` here. If the stub name changed,
   update `tools/webbuild`.
3. Record the version and the new SHA-256 above, then run `make build` and
   `make test-browser`, which runs the browser client with this bundle.
