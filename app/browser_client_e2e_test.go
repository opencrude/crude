package app

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/app/internal/webpage"
	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/internal/termstream"
)

// nodeClient drives the WebAssembly browser client in Node through
// testdata/webclient_node.mjs.
type nodeClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	events  chan nodeEvent
	readErr error // published by closing events
}

type nodeEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func (c *nodeClient) send(t *testing.T, command map[string]any) {
	t.Helper()
	line, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
}

// expect returns the data of the next event of kind. Output events that
// arrive first are collected into output.
func (c *nodeClient) expect(t *testing.T, kind string, output *strings.Builder) json.RawMessage {
	t.Helper()
	for {
		select {
		case e, ok := <-c.events:
			if !ok {
				if c.readErr != nil {
					t.Fatalf("reading browser client events before %q: %v", kind, c.readErr)
				}
				t.Fatalf("the client ended before %q", kind)
			}
			if e.Event == kind {
				return e.Data
			}
			if e.Event == "output" && output != nil {
				output.WriteString(decodeNodeBytes(t, e.Data))
				continue
			}
			t.Fatalf("client event %q %s before %q", e.Event, e.Data, kind)
		case <-time.After(30 * time.Second):
			t.Fatalf("no %q event from the client", kind)
		}
	}
}

func decodeNodeBytes(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v struct{ Base64 string }
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	b, err := base64.StdEncoding.DecodeString(v.Base64)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// startNodeClient builds the browser client for GOOS=js and starts it in
// Node, which brings the WebSocket, WebCrypto and WebAssembly of a browser.
func startNodeClient(t *testing.T) *nodeClient {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("TestBrowserClientEndToEnd needs Node 22 or later on PATH")
	}
	dir := t.TempDir()
	wasm := filepath.Join(dir, "crude.wasm")
	build := exec.Command("go", "build", "-o", wasm, "./internal/webclient")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the browser client: %v\n%s", err, out)
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	loader := filepath.Join(strings.TrimSpace(string(goroot)), "lib", "wasm", "wasm_exec.js")
	ghosttyWeb := filepath.Join("..", "third_party", "ghostty-web", "ghostty-web.js")
	cmd := exec.Command(node, "--disallow-code-generation-from-strings", filepath.Join("testdata", "webclient_node.mjs"), loader, wasm, ghosttyWeb)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &nodeClient{cmd: cmd, stdin: stdin, events: make(chan nodeEvent, 64)}
	go func() {
		defer close(c.events)
		lines := bufio.NewScanner(stdout)
		lines.Buffer(make([]byte, 64<<10), 8<<20)
		for lines.Scan() {
			var e nodeEvent
			if json.Unmarshal(lines.Bytes(), &e) == nil {
				c.events <- e
			}
		}
		c.readErr = lines.Err()
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	c.expect(t, "ready", nil)
	return c
}

// TestBrowserClientEndToEnd runs the real browser client, built for the web,
// against a real core endpoint, with the vendored ghostty-web terminal: it
// pairs with the emoji check, gets the device's hosted shell, draws its
// output, shows a Kitty image, copies to the clipboard, answers size and
// cursor queries, sends input, shows a notification, and closes when the
// owner removes the device. Only the shell is a fake,
// so that the test can see both sides of the stream.
//
// It needs Node, so it runs when CRUDE_BROWSER_E2E=1 (scripts and CI set it).
func TestBrowserClientEndToEnd(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" {
		t.Skip("set CRUDE_BROWSER_E2E=1 to run the browser client in Node")
	}
	client := startNodeClient(t)
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	if _, err := h.access.OpenPairing(ctx); err != nil {
		t.Fatal(err)
	}
	size := map[string]any{"cols": 44, "rows": 22, "width": 440, "height": 440}
	options := map[string]any{"url": "ws" + strings.TrimPrefix(address, "http") + "terminal", "pair": true, "core": h.access.Fingerprint(), "name": "Test phone"}
	maps.Copy(options, size)
	client.send(t, map[string]any{"op": "connect", "options": options})

	// The person compares the emoji on the phone with those in Crude.
	var shown struct {
		Symbols, Names  []string
		Core, HostEmoji string
	}
	if err := json.Unmarshal(client.expect(t, "pairing", nil), &shown); err != nil || len(shown.Symbols) != 7 || shown.Core != h.access.Fingerprint() {
		t.Fatalf("pairing event %+v: %v", shown, err)
	}
	if shown.HostEmoji == "" || shown.HostEmoji != remotelink.HostEmoji(h.access.Fingerprint()) {
		t.Fatalf("browser host symbols do not match Settings: %q", shown.HostEmoji)
	}
	var request coreprotocol.RemotePairingRequest
	for revision := uint64(0); request.ID == ""; {
		view, err := h.access.Watch(ctx, revision)
		if err != nil {
			t.Fatal(err)
		}
		revision = view.Revision
		if len(view.Pairing.Requests) > 0 {
			request = view.Pairing.Requests[0]
		}
	}
	if strings.Join(request.Emoji, " ") != strings.Join(shown.Symbols, " ") || request.Name != "Test phone" {
		t.Fatalf("phone shows %q, Crude shows %q for %q", shown.Symbols, request.Emoji, request.Name)
	}
	if err := h.access.Decide(ctx, request.ID, true); err != nil {
		t.Fatal(err)
	}
	client.send(t, map[string]any{"op": "answer", "match": true})
	var paired struct {
		Seed   struct{ Base64 string }
		Core   string
		Device string
	}
	if err := json.Unmarshal(client.expect(t, "paired", nil), &paired); err != nil {
		t.Fatal(err)
	}
	if paired.Core != h.access.Fingerprint() || paired.Device == "" || paired.Seed.Base64 == "" {
		t.Fatalf("paired %+v, request %+v", paired, request)
	}
	client.expect(t, "connected", nil)

	shell := nextShell(t, starts)
	if got, _ := termstream.DecodeSize(shell.expect(t, termstream.KindAttach)); got != (termstream.Size{Cols: 44, Rows: 22, Width: 440, Height: 440}) {
		t.Fatalf("shell size %+v", got)
	}
	if shell.device != paired.Device {
		t.Fatalf("shell for %q, phone paired as %q", shell.device, paired.Device)
	}

	// Output with a Kitty image, a clipboard copy and a size query.
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	png = binary.BigEndian.AppendUint32(png, 16)
	png = binary.BigEndian.AppendUint32(png, 8)
	png = append(png, 8, 6, 0, 0, 0, 0, 0, 0, 0)
	_ = shell.out.Output([]byte("\x1b[1mhello\x1b[0m" +
		"\x1b_Ga=T,f=100,i=3,U=1,c=2,r=1,q=1;" + base64.StdEncoding.EncodeToString(png) + "\x1b\\" +
		"\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("copied")) + "\x07" +
		"\x1b[18t"))
	var output strings.Builder
	var image struct {
		ID            uint32
		Format        string
		Width, Height int
	}
	if err := json.Unmarshal(client.expect(t, "image", &output), &image); err != nil || image.ID != 3 || image.Format != "png" || image.Width != 16 || image.Height != 8 {
		t.Fatalf("image %+v: %v", image, err)
	}
	var place struct{ ID, Cols, Rows int }
	if err := json.Unmarshal(client.expect(t, "place", &output), &place); err != nil || place.ID != 3 || place.Cols != 2 || place.Rows != 1 {
		t.Fatalf("placement %+v: %v", place, err)
	}
	var copied string
	if err := json.Unmarshal(client.expect(t, "clipboard", &output), &copied); err != nil || copied != "copied" {
		t.Fatalf("clipboard %q: %v", copied, err)
	}
	if output.String() != "\x1b[1mhello\x1b[0m" {
		t.Fatalf("terminal got %q", output.String())
	}
	if got := shell.expect(t, termstream.KindInput); string(got) != "\x1b[8;22;44t" {
		t.Fatalf("size answer %q", got)
	}
	// The terminal itself answers what it owns, such as the cursor report.
	_ = shell.out.Output([]byte(" world\x1b[6n"))
	if got := shell.expect(t, termstream.KindInput); string(got) != "\x1b[1;12R" {
		t.Fatalf("cursor report %q", got)
	}
	client.expect(t, "output", nil)
	client.send(t, map[string]any{"op": "screen"})
	var screen struct {
		Lines []string
		Bold  string
	}
	if err := json.Unmarshal(client.expect(t, "screen", nil), &screen); err != nil || len(screen.Lines) != 22 || screen.Lines[0] != "hello world" || screen.Bold != "hello" {
		t.Fatalf("screen %q, bold %q: %v", screen.Lines, screen.Bold, err)
	}

	client.send(t, map[string]any{"op": "input", "data": base64.StdEncoding.EncodeToString([]byte("ls -la\r"))})
	if got := shell.expect(t, termstream.KindInput); string(got) != "ls -la\r" {
		t.Fatalf("input %q", got)
	}
	client.send(t, map[string]any{"op": "resize", "size": map[string]any{"cols": 80, "rows": 30, "width": 800, "height": 600}})
	if got, _ := termstream.DecodeSize(shell.expect(t, termstream.KindResize)); got.Cols != 80 || got.Rows != 30 {
		t.Fatalf("resize %+v", got)
	}
	_ = shell.out.Write(termstream.KindNotify, termstream.EncodeNotification(termstream.Notification{Key: "tests", Title: "Tests", Body: "All passed"}))
	var notice struct{ Key, Title, Body string }
	if err := json.Unmarshal(client.expect(t, "notify", nil), &notice); err != nil || notice.Title != "Tests" || notice.Body != "All passed" {
		t.Fatalf("notification %+v: %v", notice, err)
	}
	client.send(t, map[string]any{"op": "event", "kind": termstream.EventActivated, "key": "tests"})
	if event, err := termstream.DecodeEvent(shell.expect(t, termstream.KindEvent)); err != nil || event.Key != "tests" {
		t.Fatalf("activation %+v: %v", event, err)
	}

	// The owner removes the device: the page hears why, and the kept seed
	// no longer opens anything.
	shell.quitOnStop()
	if err := h.access.Revoke(ctx, paired.Device); err != nil {
		t.Fatal(err)
	}
	var closed struct{ Reason, Message, Code string }
	if err := json.Unmarshal(client.expect(t, "closed", nil), &closed); err != nil || closed.Reason != termstream.CloseRevoked {
		t.Fatalf("closed %+v: %v", closed, err)
	}
	client.send(t, map[string]any{"op": "close"})
	client.send(t, map[string]any{"op": "late"})
	delete(options, "pair")
	options["seed"] = paired.Seed.Base64
	client.send(t, map[string]any{"op": "connect", "options": options})
	if err := json.Unmarshal(client.expect(t, "closed", nil), &closed); err != nil || closed.Reason != "refused" || closed.Code != "unknown_device" {
		t.Fatalf("revoked seed: %+v: %v", closed, err)
	}
}

// TestBrowserPairingPage compares the link preview and the handshake in
// a fresh browser profile. Neither step grants access to the browser.
func TestBrowserPairingPage(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" || !webpage.Complete() {
		t.Skip("run make web-client test-browser to check the embedded page")
	}
	// Reuse the repository's pinned browser driver when installed.
	driver := filepath.Join("..", "scripts", "demo-video")
	if _, err := os.Stat(filepath.Join(driver, "node_modules", "puppeteer-core")); os.IsNotExist(err) {
		t.Skip("the pairing page test needs the scripts/demo-video dependencies")
	}
	chrome := os.Getenv("CHROME")
	if chrome == "" {
		var err error
		chrome, err = exec.LookPath("google-chrome")
		if err != nil {
			t.Skip("set CHROME to the Chrome executable to check the pairing page")
		}
	}
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	if _, err := h.access.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	view, err := h.access.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	const script = `import assert from 'node:assert/strict';
import puppeteer from 'puppeteer-core';
const [executablePath, userDataDir, url, pin, emoji] = process.argv.slice(1);
// Chrome on Windows cannot start with the synthetic USERPROFILE from
// testhome. Keep its browser data isolated in the explicit test profile.
if (process.platform === 'win32') delete process.env.USERPROFILE;
const browser = await puppeteer.launch({executablePath, userDataDir, headless: true, pipe: true});
try {
  const page = await browser.newPage();
  page.on('pageerror', error => console.error(error));
  page.on('requestfailed', request => console.error(request.url(), request.failure()));
  page.setDefaultTimeout(10000);
  await page.setViewport({width: 390, height: 844, isMobile: true, hasTouch: true});
  const bare = url.split('#')[0];
  const sockets = [];
  const session = await page.createCDPSession();
  await session.send('Network.enable');
  session.on('Network.webSocketCreated', ({url}) => sockets.push(url));
  await page.goto(bare, {waitUntil: 'domcontentloaded'});
  await page.waitForSelector('#card-actions button', {visible: true});
  const text = () => page.$eval('#card-text', row => row.innerText);
  assert.match(await text(), /Settings.*Remote access.*Pair a device/);
  assert.match(await text(), /QR code.*link/);
  assert.equal(await page.$eval('#card-identity', row => row.hidden), true);
  assert.equal(await page.$eval('#card-actions button', button => button.innerText), 'Pair manually');
  assert.equal(sockets.length, 0);
  // Opening the full link in this tab changes only its fragment.
  await page.goto(bare + '#pair=truncated');
  await page.waitForFunction(() => document.getElementById('card-title').innerText.includes('incomplete'));
  assert.equal(await page.$eval('#card-field-label', row => row.hidden), true);
  await page.goto(url);
  const checkHost = async () => {
    const shown = await page.evaluate(() => {
      const pin = document.getElementById('card-pin');
      const emoji = document.getElementById('card-host-emoji');
      return [pin.innerText, emoji.innerText, emoji.offsetHeight > 0 &&
        emoji.getBoundingClientRect().top >= pin.getBoundingClientRect().bottom];
    });
    assert.deepEqual(shown, [pin, emoji, true]);
  };
  await page.waitForSelector('#card-field', {visible: true});
  await page.waitForSelector('#card-pin', {visible: true});
  assert.equal(sockets.length, 0);
  await checkHost();
  assert.equal(await page.$eval('#card-emoji', row => row.hidden), true);
  await page.click('#card-actions .primary');
  await page.waitForSelector('#card-emoji span:nth-child(7)', {visible: true});
  await checkHost();
  // A plain address still supports an explicit, two-screen comparison.
  await page.reload({waitUntil: 'domcontentloaded'});
  await page.waitForSelector('#card-field', {visible: true});
  assert.equal(await page.$eval('#card-identity', row => row.hidden), true);
  await page.click('#card-actions .primary');
  await page.waitForSelector('#card-emoji span:nth-child(7)', {visible: true});
  await checkHost();
} catch (error) {
  console.error(error);
  process.exitCode = 1;
} finally {
  await browser.close();
}`
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", script, chrome, t.TempDir(), view.URL,
		remoteconn.DisplayFingerprint(view.Fingerprint), remotelink.HostEmoji(view.Fingerprint))
	cmd.Dir = driver
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser pairing page: %v\n%s", err, out)
	}
}

// TestBrowserPageScripts checks that every script the page loads parses as
// a module in Node's JavaScript engine, the one Chrome uses, and that the
// page reads the pairing links that the core makes.
func TestBrowserPageScripts(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" {
		t.Skip("set CRUDE_BROWSER_E2E=1 to check the page scripts with Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("TestBrowserPageScripts needs Node 22 or later on PATH")
	}
	static := filepath.Join("internal", "webpage", "static")
	dir := t.TempDir()
	for _, name := range []string{"crude.js", "input.js", "pairing.js", "sw.js"} {
		source, err := os.ReadFile(filepath.Join(static, name))
		if err != nil {
			t.Fatal(err)
		}
		module := filepath.Join(dir, strings.TrimSuffix(name, ".js")+".mjs")
		if err := os.WriteFile(module, source, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", module).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", name, err, out)
		}
	}

	keys := `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
const {fitGrid, gridPoint, softKey, FileOffer} = await import(pathToFileURL(process.argv[1]));
const cellAt = (x, y, clamp = false) => gridPoint(x, y, {width:8.5, height:16}, {cols:40, rows:12}, clamp);
assert.deepEqual(cellAt(339.9, 191.5), {col:40, row:12});
assert.equal(cellAt(340, 191), null);
assert.equal(cellAt(-0.2, 0), null);
assert.equal(cellAt(9, 192), null);
assert.deepEqual(cellAt(-0.2, 192, true), {col:1, row:12});
const frames = [];
const drop = new FileOffer(data => frames.push(data), assert.fail);
const original = new Uint8Array(196611).map((_, i) => i % 256);
drop.offer([new File([original], 'a #雪.png')], 32, 7);
const id = drop.active.id;
assert.equal(frames.shift(), '\x1b]72;t=M:o=1:x=32:y=7:i='+id+';text/uri-list\x1b\\');
await drop.request('t=r:x=1:y=1:p=0:i='+id);
assert.equal(frames.length, 0);
await drop.request('t=r:x=1:p=0:i='+id);
assert.match(frames.shift(), /s=\d+:p=0;/);
await drop.request('t=r:x=1:y=1:p=0:i='+id);
await drop.request('t=r:x=1:y=1:p=0:i='+id);
assert.equal(frames.length, 1);
await drop.request('t=r:x=1:y=1:p=196608:i='+id);
assert.equal(frames.length, 2);
const chunks = [...frames.join('').matchAll(/:p=\d+;([a-zA-Z0-9+/=]+)\x1b/g)];
assert.deepEqual(Buffer.concat(chunks.map(match => Buffer.from(match[1], 'base64'))), Buffer.from(original));
await drop.request('t=r:o=1:i='+id);
assert.equal(drop.active, null);
// A disconnected viewer must not deliver a late read through its successor.
let release;
const slow = {name: 'slow.txt', size: 3, slice: () => ({
  arrayBuffer: () => new Promise(resolve => { release = resolve; }),
})};
drop.offer([slow], 1, 2);
const slowID = drop.active.id;
await drop.request('t=r:x=1:p=0:i='+slowID);
const late = drop.request('t=r:x=1:y=1:p=0:i='+slowID);
drop.clear();
drop.offer([new File(['other'], 'other.txt')], 1, 2);
const before = frames.length;
release(new Uint8Array([1, 2, 3]).buffer);
await late;
assert.equal(frames.length, before);
drop.clear();
// Redmi, 1080px across. Do not lose the last two columns, clip the
// dock on fullscreen changes or pin the short header to the cutout.
const cell = {width:24/2.75, height:42/2.75};
for (const h of [731, 851, 821, 354, 312, 731]) {
  const grid = fitGrid({width:392.72729, height:h}, cell, 2.75, true);
  assert.equal(grid.cols, 45);
  assert.ok(grid.top + grid.rows * cell.height <= h + 0.19);
  if (h < 400) assert.ok(grid.top >= 9);
  else assert.equal(grid.rows, Math.floor(h/cell.height));
}
assert.deepEqual(fitGrid({width:320,height:144}, {width:8,height:16}, 1, false), {cols:40,rows:9,top:0});
const edits = [
  {inputType:'insertText', data:'a'}, {inputType:'insertText', data:'s'},
  {inputType:'deleteContentBackward'}, {inputType:'insertText', data:'سلام'},
  {inputType:'insertCompositionText', data:'中', isComposing:true},
  {inputType:'insertText', data:'中', isComposing:true},
  {inputType:'insertFromPaste', data:'paste'}, {inputType:'insertText', data:'a', defaultPrevented:true},
  {inputType:'insertParagraph'}, {inputType:'deleteContentForward'}, {inputType:'insertLineBreak'},
];
assert.equal(edits.map(softKey).join(''), 'as\x7fسلام\r\x1b[3~\r');`
	if out, err := exec.Command(node, "--input-type=module", "-e", keys, filepath.Join(dir, "input.mjs")).CombinedOutput(); err != nil {
		t.Fatalf("input.js: %v\n%s", err, out)
	}

	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := identity.Public().Fingerprint()
	cases := map[string]any{
		"link":      "#pair=" + fingerprint,
		"upper":     "#pair=" + strings.ToUpper(fingerprint),
		"short":     "#pair=" + fingerprint[1:],
		"other":     "#x=1&pair=" + fingerprint,
		"socket":    []string{"terminal", "https://phone.example.ts.net/crude/?a=1#pair=" + fingerprint},
		"plainhttp": []string{"terminal", "http://127.0.0.1:7340/"},
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	script := `import {pathToFileURL} from 'node:url';
const m = await import(pathToFileURL(process.argv[1]));
const c = JSON.parse(process.argv[2]);
const out = {};
for (const [k, v] of Object.entries(c)) out[k] = Array.isArray(v) ? m.socketURL(v[0], v[1]) : m.pairingFingerprint(v);
console.log(JSON.stringify(out));`
	out, err := exec.Command(node, "--input-type=module", "-e", script, filepath.Join(dir, "pairing.mjs"), string(input)).CombinedOutput()
	if err != nil {
		t.Fatalf("pairing.js: %v\n%s", err, out)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("pairing.js printed %q: %v", out, err)
	}
	want := map[string]string{
		"link":      fingerprint,
		"upper":     fingerprint,
		"short":     "",
		"other":     fingerprint,
		"socket":    "wss://phone.example.ts.net/crude/terminal",
		"plainhttp": "ws://127.0.0.1:7340/terminal",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}
