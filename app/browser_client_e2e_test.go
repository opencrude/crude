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
	"strconv"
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
	if err := json.Unmarshal(client.expect(t, "pairing", nil), &shown); err != nil || len(shown.Symbols) != remotelink.SASLength || shown.Core != h.access.Fingerprint() {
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
const [executablePath, userDataDir, url, pin, emoji, codeLength] = process.argv.slice(1);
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
  // A device without a link gets the way to the code first.
  assert.match(await text(), /Remotes.*Pair a device.*(scan|link)/);
  assert.equal(await page.$eval('#card-identity', row => row.hidden), true);
  assert.equal(await page.$eval('#card-actions button', button => button.innerText), 'Pair without the code');
  assert.equal(sockets.length, 0);
  // Opening the full link in this tab changes only its fragment.
  await page.goto(bare + '#pair=truncated');
  await page.waitForFunction(() => document.getElementById('card-title').innerText.includes('missing'));
  assert.equal(await page.$$eval('#card-actions button', buttons => buttons.length), 0);
  await page.goto(url);
  // The identity is for a person who opens Details. It never leads a page.
  const checkHost = async () => {
    assert.equal(await page.$eval('#card-details', row => row.open || row.hidden), false);
    assert.equal(await page.$eval('#card-pin', row => row.checkVisibility()), false);
    await page.click('#card-details summary');
    const shown = await page.evaluate(() => {
      const pin = document.getElementById('card-pin');
      const emoji = document.getElementById('card-host-emoji');
      return [pin.innerText, emoji.innerText, emoji.offsetHeight > 0 &&
        emoji.getBoundingClientRect().top >= pin.getBoundingClientRect().bottom];
    });
    assert.deepEqual(shown, [pin, emoji, true]);
  };
  const buttons = () => page.$$eval('#card-actions button', all => all.map(button => button.innerText));
  await page.waitForSelector('#card-actions .primary', {visible: true});
  assert.equal(sockets.length, 0);
  assert.deepEqual(await buttons(), ['Pair']);
  await checkHost();
  assert.equal(await page.$eval('#card-code', row => row.hidden), true);
  await page.click('#card-actions .primary');
  const checkCode = async () => {
    await page.waitForSelector('#card-code figure', {visible: true});
    assert.equal(await page.$$eval('#card-code figure', tiles => tiles.length), Number(codeLength));
  };
  await checkCode();
  // The link proved the computer, so this device asks nothing more.
  assert.deepEqual(await buttons(), ['Cancel']);
  await checkHost();
  // A plain address still supports an explicit, two-screen comparison.
  await page.reload({waitUntil: 'domcontentloaded'});
  await page.waitForSelector('#card-actions button', {visible: true});
  assert.equal(await page.$eval('#card-identity', row => row.hidden), true);
  await page.click('#card-actions button');
  await checkCode();
  assert.deepEqual(await buttons(), ['They match', 'They don\u2019t match']);
  await checkHost();

  // Exercise the page's clipboard event without a real clipboard or
  // admitting a browser to a shell. Only this test page gets the stub.
  await page.reload({waitUntil: 'domcontentloaded'});
  await page.waitForSelector('#card-actions button', {visible: true});
  await page.evaluate(() => {
    globalThis.crudeClient.connect = ({on}) => {
      globalThis.sendToPage = on;
      on('connected');
      return {event() {}, resize() {}, input() {}, close() {}};
    };
    Object.defineProperty(navigator, 'clipboard', {value: {writeText: async text => { globalThis.copied = text; }}});
  });
  await page.click('#card-actions button');
  await page.waitForFunction(() => document.getElementById('card-title').innerText === 'Paired');
  await page.waitForSelector('#overlay', {hidden: true});
  await page.evaluate(() => sendToPage('clipboard', 'first'));
  await page.waitForFunction(() => globalThis.copied === 'first' && document.getElementById('toast').textContent === 'Copied');
  const multiline = '  selected <strong>text</strong>\nsecond line  ';
  await page.evaluate(text => {
    navigator.clipboard.writeText = async () => { throw new Error('denied'); };
    sendToPage('clipboard', text);
  }, multiline);
  await page.waitForSelector('#toast button', {visible: true});
  assert.equal(await page.evaluate(() => document.body.innerText.includes('second line')), false);
  await page.click('#toast button');
  const selected = await page.$eval('#card textarea', field =>
    field.readOnly && field.value.slice(field.selectionStart, field.selectionEnd));
  assert.equal(selected, multiline);
  await page.click('#card-actions button');
  assert.equal(await page.$('#card textarea'), null);
} catch (error) {
  console.error(error);
  process.exitCode = 1;
} finally {
  await browser.close();
}`
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", script, chrome, t.TempDir(), view.URL,
		remoteconn.DisplayFingerprint(view.Fingerprint), remotelink.HostEmoji(view.Fingerprint), strconv.Itoa(remotelink.SASLength))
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
const {fitGrid, gridPoint, softKey, BackSteps, FileOffer, Finger, SoftKeyboard} = await import(pathToFileURL(process.argv[1]));
// touch plays one finger from (100, 300): [dx, dy, ms] steps, 90 ms by
// default between press and release. It returns what the finger did.
const touch = (steps, up = 90) => {
  const f = new Finger(100, 300, 0, {width:8.73, height:15.27});
  const did = {rows:0, columns:0, drags:0};
  for (const [dx, dy, at] of steps) {
    const moved = f.move(100 + dx, 300 + dy, at);
    if (moved?.rows) did.rows += moved.rows;
    if (moved && 'columns' in moved) { did.columns = moved.columns; did.drags++; }
  }
  return {...did, axis: f.axis, ...f.end(up)};
};
// A real tap rolls. It stays a tap until something on the screen moved.
for (const slip of [[], [[4, 11, 60]], [[13, 3, 60]], [[-15, 4, 60]], [[3, 14, 80]], [[6, -12, 80]]]) {
  const did = touch(slip);
  assert.ok(did.tap && !did.rows && !did.drags, 'a tap that slipped ' + JSON.stringify(slip) + ' did ' + JSON.stringify(did));
}
// A drag keeps the content under the finger from its first row.
let did = touch([[2, -12, 30], [3, -31, 60], [4, -62, 90]], 200);
assert.ok(!did.tap && did.rows === 4 && did.vy === 0, JSON.stringify(did));
did = touch([[2, -40, 30], [3, -20, 60]]);
assert.equal(did.rows, 1);
// A short throw is no tap; it leaves with its speed.
did = touch([[0, -7, 10], [0, -14, 20]], 25);
assert.ok(!did.tap && did.vy < -0.4, JSON.stringify(did));
// A thumb's arc stays a scroll; a sideways drag starts without a jump.
assert.equal(touch([[6, -11, 20], [60, -40, 60]]).axis, 'y');
did = touch([[17, 2, 40]]);
assert.ok(!did.tap && did.axis === 'x' && did.drags === 0, JSON.stringify(did));
did = touch([[17, 2, 40], [52, 4, 80]]);
assert.ok(did.columns === 4 && did.vx > 0.25, JSON.stringify(did));
// Back stays in Crude however often it is pressed between two touches, and
// leaves the page only after the last step. The browser skips steps that were
// added without the person, so Back alone never adds one.
const pages = {
  entries: [null], at: 0, touched: false,
  get state() { return this.entries[this.at]; },
  pushState(state) {
    assert.ok(this.touched, 'a step was added without a touch');
    this.entries = [...this.entries.slice(0, this.at + 1), state]; this.at++;
  },
};
const steps = new BackSteps(pages);
const person = act => { pages.touched = true; act(); pages.touched = false; };
person(() => steps.refill());
for (let round = 0; round < 20; round++) {
  for (let i = 0; i < 4; i++) { pages.at--; assert.ok(steps.moved(), 'Back ' + i); }
  assert.ok(pages.at > 0, 'Back left the page');
  pages.at++; assert.ok(!steps.moved(), 'Forward went back');
  person(() => steps.refill());
  assert.equal(pages.entries.length, 1 + BackSteps.count, 'the history grew');
}
assert.equal(new BackSteps(pages).step, BackSteps.count, 'a reload lost the steps');
// Back closes the keyboard and ends the focus of the text; a page that moves
// the focus itself, or turns, does not.
const soft = new SoftKeyboard();
assert.equal(soft.follow(true, 755, 851), null);
assert.deepEqual(soft.follow(true, 397, 851), {state:'shown', release:false});
assert.equal(soft.follow(true, 397, 851), null);
assert.deepEqual(soft.follow(true, 755, 851), {state:'gone', release:true});
soft.follow(true, 397, 851);
assert.deepEqual(soft.follow(false, 397, 851), {state:'gone', release:false});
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
// The keyboard takes rows from the bottom; the header does not move.
const tall = fitGrid({width:392.72729, height:755}, cell, 2.75, true);
const typing = fitGrid({width:392.72729, height:397.09}, cell, 2.75, true, tall.top);
assert.ok(tall.top > 0 && Math.abs(typing.top - tall.top) < 0.01, 'the keyboard moved the grid from ' + tall.top + ' to ' + typing.top);
assert.ok(typing.top + typing.rows * cell.height <= 397.09 + 0.19);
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

	// The terminal draws a title and its note a quarter of a row apart from
	// their rows (ui.LeadTitle), and the row beside them with them.
	leads := `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
globalThis.window = {devicePixelRatio: 1};
const {CanvasRenderer} = await import(pathToFileURL(process.argv[1]));
const cols = 12, height = 16, texts = new Map(), filled = new Set();
const ctx = new Proxy({}, {get: (o, k) => k in o ? o[k] : (...a) => {
  if (k === 'fillText') texts.set(a[0], a[2] - 12);
  if (k === 'fillRect' && a[0] === 0 && a[2] === cols * 8) filled.add(a[1] / height);
}, set: (o, k, v) => (o[k] = v, true)});
globalThis.document = {createElement: () => ({getContext: () => ({measureText: () => ({width: 8, actualBoundingBoxAscent: 11, actualBoundingBoxDescent: 3})})})};
const cell = (codepoint, bg = 1) => ({codepoint, width: 1, flags: 0, grapheme_len: 0, hyperlink_id: 0, fg_r: 9, fg_g: 9, fg_b: 9, bg_r: bg, bg_g: 0, bg_b: 0});
const line = (text, mark = 32) => [cell(mark), ...text.padEnd(cols - 1).split('').map((c) => cell(c.codePointAt(0)))];
const rows = [line(''), line('A', 0x10f100 + 4), line('b', 0x10f200 + 4), line(''), line('c'), line('')];
rows[1][3] = cell(0x58, 2); // another surface on the title's row
let dirty = new Set();
const buffer = {getCursor: () => ({x: 0, y: 5, visible: false}), getDimensions: () => ({cols, rows: rows.length}), getViewport: () => rows.flat(), isRowDirty: (y) => dirty.has(y), clearDirty() {}};
const canvas = {width: cols * 8, height: rows.length * height, getContext: () => ctx};
const renderer = new CanvasRenderer(canvas, {});
assert.equal(renderer.metrics.height, height);
renderer.render(buffer, true);
assert.deepEqual([texts.get('A'), texts.get('b'), texts.get('c')], [16 - 4, 32 + 4, 64]);
assert.equal(texts.get('X'), 16, 'text on another surface moved with the title');
filled.clear();
dirty = new Set([5]);
renderer.render(buffer);
assert.deepEqual([...filled].sort(), [4, 5]);
filled.clear();
dirty = new Set([4]); // draws row 3 again, where the note reaches
renderer.render(buffer);
assert.deepEqual([...filled].sort(), [2, 3, 4, 5]);`
	bundle, err := os.ReadFile(filepath.Join("..", "third_party", "ghostty-web", "ghostty-web.js"))
	if err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(dir, "ghostty-web.mjs")
	if err := os.WriteFile(module, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--input-type=module", "-e", leads, module).CombinedOutput(); err != nil {
		t.Fatalf("ghostty-web.js: %v\n%s", err, out)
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

// TestBrowserTerminalDrawsOnlyChanges renders the page's terminal at the cell
// size and pixel ratio of a real phone, where the canvas size in device
// pixels is a fraction. A frame with no change must draw nothing, a changed
// row must not draw the screen, and a full frame must read the screen once:
// the page once drew every row on every animation frame, so each slide,
// scroll and tap on the phone waited for it.
func TestBrowserTerminalDrawsOnlyChanges(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" {
		t.Skip("set CRUDE_BROWSER_E2E=1 to check the page's terminal with Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("TestBrowserTerminalDrawsOnlyChanges needs Node 22 or later on PATH")
	}
	source, err := os.ReadFile(filepath.Join("..", "third_party", "ghostty-web", "ghostty-web.js"))
	if err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(t.TempDir(), "ghostty-web.mjs")
	if err := os.WriteFile(module, source, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
globalThis.self = globalThis;
globalThis.window = globalThis;
globalThis.devicePixelRatio = 2.75;
let calls = [], sized = 0;
const newCanvas = () => {
  let width = 300, height = 150;
  const state = {measureText: () => ({width: 8.4, actualBoundingBoxAscent: 10.5, actualBoundingBoxDescent: 2.2})};
  const ctx = new Proxy(state, {
    get: (own, key) => key in own ? own[key] : (...args) => { calls.push([key, ...args]); },
    set: (own, key, value) => { own[key] = value; return true; },
  });
  return {
    style: {}, getContext: () => ctx,
    get width() { return width; }, set width(v) { width = Math.trunc(v); sized++; },
    get height() { return height; }, set height(v) { height = Math.trunc(v); sized++; },
  };
};
globalThis.document = {createElement: newCanvas};
const {CanvasRenderer, Ghostty} = await import(pathToFileURL(process.argv[1]));
const ghostty = await Ghostty.load();
const cols = 45, rows = 47;
const term = ghostty.createTerminal(cols, rows, {});
const renderer = new CanvasRenderer(newCanvas(), {fontSize: 14, fontFamily: 'mono', cursorBlink: true});
clearInterval(renderer.cursorBlinkInterval); // the test blinks the cursor itself
renderer.cursorVisible = true;
renderer.resize(cols, rows);
assert.equal(rows * renderer.metrics.height * 2.75, 1974.0000000000002, 'this size no longer has the fraction that the test is about');
const draw = (force = false) => {
  calls = []; sized = 0; let reads = 0;
  const read = term.getViewport;
  term.getViewport = function () { reads++; return read.call(this); };
  const drew = renderer.render(term, force, 0, null, 0);
  term.getViewport = read;
  return {drew, calls: calls.length, texts: calls.filter(([name]) => name === 'fillText').map(([, text]) => text).join(''), sized, reads};
};
for (let row = 1; row <= rows; row++) term.write('\x1b[' + row + ';1Hrow\x1b[44m  \x1b[0m' + String.fromCharCode(64 + row));
const full = draw(true);
assert.equal(full.reads, 1, 'a full frame read the screen again for each row');
assert.equal(full.sized, 0, 'a frame changed the size of the canvas');
assert.equal(full.texts.length, rows * 4, 'blank cells drew text');
draw();
const idle = draw();
assert.deepEqual(idle, {drew: false, calls: 0, texts: '', sized: 0, reads: 0}, 'a frame without a change drew');
// A blink draws the cursor's row, once.
renderer.cursorVisible = false;
assert.equal(draw().texts.length, 4);
assert.equal(draw().calls, 0);
renderer.cursorVisible = true;
assert.equal(draw().texts.length, 4);
assert.equal(draw().calls, 0);
// One changed row draws with its neighbors, where tall glyphs may reach.
term.write('\x1b[?25l\x1b[10;1H');
draw(); draw();
term.write('ROW');
const one = draw();
assert.ok(one.drew && one.texts.includes('ROW') && one.texts.length <= 12, 'one row drew ' + one.texts);
`
	if out, err := exec.Command(node, "--input-type=module", "-e", script, module).CombinedOutput(); err != nil {
		t.Fatalf("terminal frames: %v\n%s", err, out)
	}
}
