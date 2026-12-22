# Browser shell

> Status: Current reference — the browser client, its end-to-end link,
> pairing, and the shell that the core hosts for each paired browser.

The `crude` binary carries a complete browser client. A phone, tablet, TV or
other computer opens the core's address in Chrome, Safari or Firefox, pairs
once, and gets the full Crude shell in the page: the same TUI, drawn by
Ghostty's terminal core built for the web, with Kitty images, touch, the
clipboard, notifications and the browser's Back button.

There is no relay, no account and no telemetry. The core serves one local
web endpoint. Use automatic LAN HTTPS, a system certificate, PEM files,
Tailscale or your own reverse proxy. Every byte of a session is sealed end to
end between the device and the core, so a proxy that ends TLS sees only
ciphertext.

## Parts

| Part | Where | Job |
|---|---|---|
| Web endpoint | `app/core_remote.go` | One HTTP or HTTPS listener: the page, `/link` and `/terminal` |
| End-to-end link | `core/remotelink` | Hybrid post-quantum handshake, emoji check, sealed records |
| Admission | `core/remoteaccess` | Core identity, paired devices, the pairing window, revocation |
| Hosted shell | `app/web_terminal.go`, `app/web_shell.go` | One `crude -web-shell` process for each connected browser device |
| Terminal stream | `internal/termstream` | Frames between the browser and its hosted shell |
| Browser client | `app/internal/webclient` | Go program built for `GOOS=js`: binds the session to the page |
| Browser session | `app/internal/browsersession` | Link, stream, Kitty graphics, clipboard; no browser code, so it builds and is tested on every platform |
| Page | `app/internal/webpage` | `index.html`, `crude.js`, `pairing.js`, `crude.css`, service worker, embedded bundle |
| Terminal | `third_party/ghostty-web` | Vendored ghostty-web 0.4.0 |

`go run ./tools/webbuild` (part of `make build`, `scripts/build.sh` and
`scripts/release.py`) builds the client with the same Go toolchain and writes
`crude.wasm.gz`, `wasm_exec.js` and `ghostty-web.js.gz` into
`app/internal/webpage/dist`, which the binary embeds. A binary built without
that step serves a page that says so, with status 503.

The page draws the terminal with **Crude Mono**
(`crude-mono-regular.woff2`, `crude-mono-bold.woff2`): JetBrains Mono with
the Nerd Font icons Crude and its file-type catalogue use, about 150 KB each.
`crude.js` waits for it before the first frame measures cells, so the hosted
shell always uses Nerd Font icons (`hostterm.Terminal.NerdFont`). When Crude
starts to use another icon, run `scripts/webfont.sh` with JetBrainsMono Nerd
Font 3 Regular and Bold; it fails when an icon is missing from the source.

## Endpoint

Turn it on in **Settings → Network → Remote access**. The listener is
`127.0.0.1:7340` by default and serves plain HTTP. For a trusted LAN, choose
**Listen on → All interfaces** before turning access on. This exposes the
listener on every network interface. For a single interface, enter its IP
and port instead. Turn access off before changing interfaces on the same
port. **Access** shows the host identity. Open **Advanced** for a proxy
and reconnect time. **HTTPS** offers system certificates, PEM files and
Automatic. **Paired devices** lists the devices that can connect.

For direct network access, Automatic creates and renews a self-signed
certificate for the advertised address. No system utility, administrator
rights or system trust change is needed. A browser cannot trust a new
self-signed certificate automatically. Before loading the page, compare
its certificate SHA-256 with the value on **Access**. If the device cannot
show or trust the certificate, use a certificate it trusts or an HTTPS proxy.
Do not bypass a mismatch. A browser must also support WebAssembly and WebCrypto.
The host identity below is a different value: it authenticates the link.

| Setting | Effect |
|---|---|
| Listen on | Host and port of the socket. A wildcard host listens on every interface. |
| Public address | The `https://` or `http://` address that devices open, for example the Tailscale name. It pins the `Host` header (a request for another name gets 421), it is the extra WebSocket origin, and its path becomes the prefix that the endpoint strips. |
| Certificate and key files | Choose both files in the file picker, then choose **Use files**. A renewed certificate on disk applies to the next connection; a broken renewal keeps the last good one. |
| Reconnect time | How long a hosted shell waits for its device to come back (default 900 seconds). |

Paths below the public address:

| Path | Serves |
|---|---|
| `/link` | WebSocket: a native Crude client's end-to-end link to the core session protocol |
| `/terminal` | WebSocket: a browser's end-to-end link to its hosted shell |
| anything else | The page and its files, with strong ETags, gzip negotiation and a strict content security policy (no inline script or style, `connect-src 'self'`) |

WebSockets refuse other origins and compression: records are sealed and
random, and compressed sizes would leak plaintext lengths. The endpoint pings
every idle socket, which keeps proxies such as nginx from closing it after 60
idle seconds and finds a phone that slept.

Native clients add a web connection under **Remotes** with the core's
`https://` address and the core fingerprint. They refuse plain `http://`
unless the host is a loopback address.

### Tailscale

```
tailscale serve --bg http://127.0.0.1:7340
```

Set the public address to the `https://<machine>.<tailnet>.ts.net` name that
Tailscale prints.

### nginx

```
location /crude/ {
    proxy_pass http://127.0.0.1:7340/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
}
```

Set the public address to `https://example.org/crude`.

## Pairing

1. On the computer, select **Pair a device** at the bottom of **Settings →
   Network → Remote access → Access**. The pairing page shows the time left
   in the five-minute window. **Copy link** copies the same address and host
   pin as the QR code (`<public address>/#pair=<fingerprint>`). The window
   expires, not the host identity. Back returns to Access. **Resume pairing**
   does not extend the window. **Stop pairing** closes it immediately.
   The comparison replaces the code when a device requests access.
2. On the device, open the link. Before you select **Pair**, the browser
   shows the grouped host identity from the link and its four emoji on the
   next line. Select **Pair** to start the handshake. A paired browser can
   reconnect at the plain address. An unpaired browser at that address
   explains where to get the QR code and link. Open the full link in the
   same tab, or select **Pair manually** to see the identity during the
   handshake. A damaged link never starts an unpinned pairing.
3. Check the grouped host identity on both screens. Four emoji below it help
   you recognize the host. They do not authenticate it. Compare all seven
   emoji in the separate **Pairing code** in order.
   The device answers on its screen; the owner accepts or refuses the named
   request on the computer. Either "no" cancels.
4. The core saves the device and the page saves its identity. The window
   admits one device and then closes.

A device opened with a pairing link pins that fingerprint: the handshake
stops if the core's identity is another one. Without a link, the emoji check
is what proves that no one is in the middle. Later connections pin the core identity that pairing saved; a changed
identity stops the page with a warning and never pairs again on its own.

The seven pairing emoji come from both nonces, both key shares and both identities, fixed
by a commitment that the device sends before it sees the core's values. An
attacker in the middle gets one guess in 2^42 for each pairing attempt.
Refusals are typed: `unknown_device`, `pairing_closed`, `pairing_refused`,
`version` and `busy`.

**Remote access → Paired devices** lists paired devices. **Remove** removes a device at once:
its link closes, its hosted shell stops, and its saved identity no longer
opens anything (the page offers to pair again).

## Link

`core/remotelink` runs inside any ordered message carrier; the WebSocket is
the production carrier, and the link trusts nothing about it.

| Step | Contents |
|---|---|
| 1 device → core | version, mode (connect or pair), commitment |
| 2 core → device | X25519 share, ML-KEM-768 encapsulation key, nonce, core identity |
| 3 device → core | revealed share, identity, nonce and name; ML-KEM ciphertext; device signature over 1–3 |
| 4 core → device | core signature over 1–3 |

- Identities are Ed25519 plus ML-DSA-65 key pairs from one 32-byte seed.
  Both signatures must verify. A device ID is a hash of its public identity
  (base64url); a fingerprint is 32 base32 characters.
- Session keys come from HKDF-SHA256 over the X25519 and ML-KEM shared
  secrets and the transcript, so the link stays private while either
  exchange holds.
- Records are ChaCha20-Poly1305 with a counter nonce, at most 32 KiB of data,
  in carrier messages of at most 64 KiB. Each direction moves to a new key
  after 16384 records, 64 MiB or five minutes and erases the old key.
- The handshake must finish in 20 seconds. `Link.Close` sends a sealed close
  record when it can and never waits behind a stuck write.

## Device identities

- **Browser:** IndexedDB, one record per origin. The page requires a secure
  context (HTTPS or browser-trusted loopback) and Web Crypto. It wraps the
  seed with a non-extractable AES-GCM key before storing it. The HTTP
  listener behind an HTTPS proxy does not require a separate certificate.
- **Native client:** the system keychain, with an optional private file when
  the person allows it.
- **Core:** `link-identity.json` and `devices.json` in its private remote
  access directory. Devices saved by a Crude before the web link hold no link
  identity and must pair again.

## Hosted shell

A browser device that connects to `/terminal` gets its own shell: the core
starts `crude -web-shell <device>`, whose standard input and output carry the
terminal stream instead of a console. The shell connects back to the core as
a local session narrowed to that device (`Hello.Device`), which the core
accepts only on the local carrier and only for a paired device, and which
never gains host administration. Each device has a private composer profile
(`web-<device>`), so its drafts and state are its own.

- One shell for each device. A second tab of the same device takes the shell
  over; the first tab is told `replaced`.
- When the page goes away, the shell keeps running for the session grace and
  the next connection of that device attaches to it again, redrawn.
- **Revoke** or turning remote access off ends the stream with `revoked` and
  stops the shell.
- A shell that cannot start sends one short line (`failed`); a page that
  speaks another stream version gets `version`.

### Terminal stream

Each frame is a kind byte, a uvarint length and at most 32 KiB of payload.

| Kind | Direction | Payload |
|---|---|---|
| Hello 1 | browser → core | stream version, size in cells and device pixels |
| Input 2 | browser → shell | bytes from the keyboard, mouse, paste and terminal answers |
| Resize 3 | browser → shell | new size |
| Event 4 | browser → shell | `activated` (a notification click), notification permission state, `pointer` (`touch` or `mouse`, after each connect and on a change) and `gesture` (`swipe-right`, `swipe-left`) |
| Attach 5 | core → shell | size of the viewer that attached |
| Output 16 | shell → browser | terminal output |
| Notify 17, Withdraw 18 | shell → browser | desktop notifications |
| Close 19 | core → browser | reason and message |
| Keyboard 20 | shell → browser | 1 shows the on-screen keyboard, 0 hides it: the focus moved into or out of text |

## Browser bridge

The Go client publishes `globalThis.crudeClient`:

```
const identity = crudeClient.hostIdentity(pin); // core and hostEmoji for the link preview
const handle = crudeClient.connect({ url, pair, core, name, seed, cols, rows, width, height, on });
handle.input(bytesOrString); handle.resize(size); handle.event(kind, key);
handle.answer(match); handle.close();
```

`on(type, data)` gets `pairing`, `paired` (seed, core, device), `connected`,
`output`, `image`, `place`, `delete`, `clipboard`, `drop`, `notify`, `withdraw`,
`keyboard` (show) and `closed` (reason, code, message). After `close`, the handle's methods do
nothing.

The client takes out of the output what a canvas terminal cannot do itself:

- **Kitty graphics** (APC `G`): transmissions in RGB, RGBA or PNG, zlib,
  chunked, with Unicode placeholders. The page draws the pictures over the
  placeholder cells after each frame. Limits keep a hostile stream from
  holding memory.
- **OSC 52**: copies to the browser clipboard (reads are refused).
- **OSC 72**: the page offers files from a trusted browser drop, with the
  zero-based cell at release. The shell requests the URI list, then the
  selected files by index after review. The browser adds an offer ID, offset
  and length. It supplies at most 192 KiB per request in 4096-byte encoded
  chunks. Only the next window of the active file is readable. Cancel,
  expiry and disconnect release those objects. No local browser path is
  opened on the server. See [desktop file drops](text-input.md#desktop-file-drops).
- **XTWINOPS 14t, 16t, 18t**: answered from the real cell and pixel size.

The hosted TUI uses raw output. No PTY driver converts line feeds to CRLF.
The current grid follows the device from the startup chooser to the workspace.
The browser sends pixel and cell sizes again when the keyboard or orientation
changes. `fitGrid` measures the available space in whole device pixels
without reserving a desktop scrollbar. The terminal and image canvases
share an origin. Camera and gesture insets stay outside the grid. A short
viewport keeps a small gap above the single-line header. It does not have
another layout for the IDE.

On touch screens, tap to click, hold for a context menu, drag up or down to
scroll and pinch to change the font size. A press shows a ripple under the
finger at once. A horizontal swipe goes to Crude, which opens or closes its
navigation drawer. The first tap in a browser tab takes the full screen; if
the person leaves full screen, the page stays windowed for that visit. Crude
asks for the on-screen keyboard when the focus moves into text and puts it
away when the focus leaves text, so a tap in a file or the composer opens the
keyboard. The key bar shows only while the keyboard is up; otherwise its row
goes to the terminal. The keyboard button toggles text entry. **•••**
opens Alt, Home, End, page keys, Paste and the notification permission action.
The latter never covers a terminal cell. Hardware keys and IME commits go
through Ghostty. `input.js` maps unconsumed `beforeinput` edits, such as
Android text, deletion and line breaks. Back closes the extra keys first,
then acts as Esc while connected. The page retries when the network returns.
Closing a handle uses no dynamic JavaScript, including after a dropped link.

## What the page trusts

The link protects the session, but the page's own code arrives over the hop
that serves the page. Serve it over HTTPS (Tailscale Serve, your proxy or a
certificate) and from a proxy that you control. A proxy that can change the
page's scripts can read what the page shows; it cannot read another device's
sessions or pair a device without the owner's approval on the computer.

## Tests

| Test | Covers |
|---|---|
| `make web-client test-browser` (`TestBrowserPairingPage`, with Chrome and the `scripts/demo-video` dependencies installed) | Opens a host-generated link in an isolated headless browser. Checks the grouped identity and matching emoji below it before and after pressing **Pair**. Set `CHROME` if `google-chrome` is not on PATH. |
| `make test-browser` (`TestBrowserClientEndToEnd`, `TestBrowserPageScripts`) | The client built for the web, in Node with the vendored ghostty-web terminal core, against a real endpoint, and the page's scripts and pairing links: pairing with the emoji, the hosted stream, output and screen contents, Kitty image, clipboard, size and cursor answers, input, resize, notifications, revoke, a revoked seed |
| `core/remotelink` tests, `FuzzAccept`, `FuzzRecord` | Handshake, refusals, pinning, ratchet, close |
| `core/remoteaccess` tests, `FuzzCoreRemoteAuthority`, `FuzzCoreRemoteRegistry` | Window, decisions, revocation, registry files |
| `app/web_terminal_test.go` | One shell for each device, takeover, grace, revoke, refusals |
| `app/internal/browsersession` tests, `FuzzOutputFilter` | Session, pairing, Kitty graphics, OSC 52, size answers |
| `internal/termstream` tests, `FuzzFrames` | Frame bounds and payloads |
| `app/internal/webpage` tests | Missing bundle, gzip, validators, security headers, placeholder table |
| `scripts/protocol_netem.sh` | The web carrier under loss and delay |
