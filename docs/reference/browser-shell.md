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

**Pair a device** turns it on: when no other device can reach this computer
yet, it asks **Let other devices connect?** first, and **Allow** saves
**Remote access** on and **Reachable from → Your network** in one change.
The same settings are in **Settings → Network → Remote access**. The listener
is `127.0.0.1:7340` by default and serves plain HTTP; **Your network** listens
on every network interface. For a single interface, enter its IP and port
instead. The core moves a port from one interface to another by itself: it
releases the old socket, and takes it back when the new one or the save fails.
Open **Advanced** for a proxy and reconnect time. **HTTPS** offers system
certificates, PEM files and Automatic. **Paired devices** lists the devices
that can connect.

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
| Reachable from | Host and port of the socket. A wildcard host listens on every interface. |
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

Pairing takes one tap on the device and one answer on the computer.

1. On the computer, open **Remotes → Pair a device** (or **Settings → Network
   → Remote access → Pair a device**) and scan the code with the phone. **Copy
   link** copies the same address and host pin as the code
   (`<public address>/#pair=<fingerprint>`). The window stays open for five
   minutes. It expires, not the host identity.
2. The phone asks **Pair this phone?** Tap **Pair**. The page then shows four
   pictures and waits. The link proved the computer, so the phone asks nothing
   more.
3. The computer asks **Pair Android Chrome?** and shows its four pictures.
   **They match** admits the device. **They don't match** refuses it.
4. The core saves the device and the page saves its identity. The window
   admits one device and then closes.

The name of the device, the host identity and the certificate are in
**Details**, closed, on both screens. They are for a person who wants to check
more. The host's own four emoji help to recognize it and do not authenticate it.

A device opened with a pairing link pins that fingerprint: the handshake checks
the core's identity and signature against it before the pictures show, and stops
if the core is another one. A device at the plain address first gets the way to
the code. **Pair without the code** compares the pictures on both screens: then
that check is what proves that no one is in the middle. A damaged link never
starts an unpinned pairing. Later connections pin the core identity that pairing
saved; a changed identity stops the page with a warning and never pairs again on
its own.

The owner can take the whole window to answer. The core reads the link all that
time (`Link.readAhead`): a WebSocket sees a pong, and the peer's close, only
during a read. So a phone that waits stays connected, and a phone that leaves
takes its question off the computer's screen.

The four pairing emoji come from both nonces, both key shares and both identities,
fixed by a commitment that the device sends before it sees the core's values.
`core/remotelink` defines the code length and symbol table.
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
| Keyboard 20 | shell → browser | the on-screen keyboard for the focus: 0 none, 1 prose, 2 code or a terminal (with the key bar), 3 a number |
| PickFiles 21 | shell → browser | the zero-based cell of the composer that asked: open the device's file chooser and offer the chosen files there |

The core relays every shell → browser kind above to the attached viewer
(`relayOutput`); a kind it does not relay never reaches the page.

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
`keyboard` (show), `pick` (x, y) and `closed` (reason, code, message). After `close`, the handle's methods do
nothing.

The client takes out of the output what a canvas terminal cannot do itself:

- **Kitty graphics** (APC `G`): transmissions in RGB, RGBA or PNG, zlib,
  chunked, with Unicode placeholders. The page draws the pictures over the
  placeholder cells after each frame. Limits keep a hostile stream from
  holding memory.
- **OSC 52**: copies to the browser clipboard (reads are refused). If the
  browser blocks a copy, the notice offers **Show text** without displaying
  the contents. **Show text** opens a box with the text already selected.
  Use the browser's Copy action, then select **Done** to return to the terminal.
- **OSC 72**: the page offers files from a trusted browser drop, with the
  zero-based cell at release. The shell requests the URI list, then the
  selected files by index after review. The browser adds an offer ID, offset
  and length. It supplies at most 192 KiB per request in 4096-byte encoded
  chunks. Only the next window of the active file is readable. Cancel,
  expiry and disconnect release those objects. No local browser path is
  opened on the server. See [desktop file drops](text-input.md#desktop-file-drops).
- **XTWINOPS 14t, 16t, 18t**: answered from the real cell and pixel size.

The composer's paperclip on a phone sends PickFiles. The page opens the
device's chooser (files, photos or the camera) and offers the chosen files
with OSC 72 at that cell. Files chosen there attach without the drop review:
the choice was the decision. A phone puts the page in the background while
its chooser is open and the link can close; the chosen files then wait for
the next link to the same device's shell, for one minute.

A touch shell draws some shapes for the page to finish (`tui/ui/phone.go`):
the rounded corners U+10F000–U+10F003 as exact shapes, a glyph followed by
a large icon mark (U+10F010–U+10F017, U+10F01C) drawn large over two cells, a
switch (U+10F018–U+10F01B) over five cells, and a badge mark after a large icon
(U+10F020 plus a count, at most U+10F084 for “99+”) drawn as a native badge on
the icon's top-right corner. A lead mark (U+10F100 or U+10F200 plus a number of
cells) in the blank cell before a text moves that text a quarter of a row up or
down (`ui.LeadTitle`, `ui.LeadNote`). The terminal draws nothing for the marks
(`third_party/ghostty-web/CRUDE.md`). `scripts/webfont.sh` leaves U+10F000–
U+10F2FF out of the font.

The hosted TUI uses raw output. No PTY driver converts line feeds to CRLF.
The current grid follows the device from the startup chooser to the workspace.
The browser sends pixel and cell sizes again when the keyboard or orientation
changes. `fitGrid` measures the available space in whole device pixels
without reserving a desktop scrollbar. The terminal and image canvases
share an origin. Camera and gesture insets stay outside the grid. A short
viewport keeps a small gap above the single-line header. It does not have
another layout for the IDE.

On touch screens, tap to click, drag up or down to scroll and pinch to change
the font size. A long press selects the word under it, with handles and a bar
of commands, or opens the menu where there is no text. A page, picture or 3D
scene follows one finger each way and two fingers zoom it; a page with the pen
out gives one finger to the pen. The page follows a finger from its first step,
so Crude tells it before (`termstream.Touch`: the areas and the ends of the
selection) and gets the steps back as a `termstream.Gesture`. Components take
part through `ui.TouchSurface`, `ui.TouchCanvas`, `ui.TextPicker` and
`ui.SideScroller` (`tui/ui/touch.go`). A press shows a ripple under the
finger at once. `Finger` in `input.js` tells these apart. A finger rolls while
it taps, so a press that slips stays a tap until a row or the drawer moved. A
flick glides and stops at the end of the content; a touch on moving content
only stops it, and a touch after it came to rest is a tap. A sideways drag goes
to Crude, whose navigation drawer follows the finger. The page never asks for
full screen. Crude
asks for the on-screen keyboard when the focus moves into text and puts it
away when the focus leaves text, so a tap in a file or the composer opens the
keyboard. The key bar shows only while the keyboard is up; otherwise its row
goes to the terminal. The keyboard button toggles text entry. **•••**
opens Alt, Home, End, page keys, Paste and the notification permission action.
The latter never covers a terminal cell. Hardware keys and IME commits go
through Ghostty. `input.js` maps unconsumed `beforeinput` edits, such as
Android text, deletion and line breaks. Back closes the extra keys first.
Then, while connected, it is Esc in a desktop browser; on a phone it goes to
Crude as the gesture `back`, which closes what is open over the screen or
does what Back in the app bar does. It never stops an agent, answers a
request or clears a draft. The page keeps five steps in the browser's history
for this and adds the missing ones at each touch or key, because a browser
skips steps that a page adds without the person. Back leaves the page only
after five presses with no other touch between them. When the person closes the on-screen keyboard, the
page also takes the focus out of the text, so that the next tap does not bring
the keyboard back. The page retries when the network returns.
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
