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
	if err := json.Unmarshal(client.expect(t, "image", &output), &image); err != nil || image.ID != 3 || image.Format != "file" || image.Width != 16 || image.Height != 8 {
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
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" || !clientPage.Complete() {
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
  assert.match(await text(), /Remote.*Pair a device.*(scan|link)/);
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
  assert.deepEqual(await buttons(), ['They match', 'Do not pair']);
  await checkHost();
  // Refusing here must end the comparison, not move on to host approval.
  await page.click('#card-actions .danger');
  await page.waitForFunction(() => document.getElementById('card-title').innerText === 'Not paired');
  assert.equal(await page.$eval('#card-code', row => row.hidden), true);
  assert.deepEqual(await buttons(), ['Pair without the code']);

  // Exercise the page's clipboard event without a real clipboard or
  // admitting a browser to a shell. Only this test page gets the stub.
  await page.reload({waitUntil: 'domcontentloaded'});
  await page.waitForSelector('#card-actions button', {visible: true});
  await page.evaluate(() => {
    localStorage.setItem('crude.runOn', 'computer'); // the stub is that shell
    globalThis.crudeClient.connect = ({on,cols,rows}) => {
      globalThis.grid = {cols,rows};
      globalThis.gestures = [];
      globalThis.sendToPage = on;
      on('paired', {seed: new Uint8Array(32), core: 'core', device: 'device'});
      on('connected');
      return {event(kind, data) { if (kind==='gesture') gestures.push(JSON.parse(data)); }, resize() {}, input() {}, close() {}};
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

  // A real two-finger pinch should paint the old bitmap while the shell is
  // silent. Keep it through a delete, an old frame and a delayed decode.
  const mid = await page.evaluate(() => {
    const canvas = document.querySelector('#terminal canvas');
    const rect = canvas.getBoundingClientRect();
    const {cols, rows} = grid;
    const width = canvas.width / cols, height = canvas.height / rows;
    const area = {x: 4, y: 5, w: 20, h: 20};
    const w = area.w * width, h = area.h * height;
    globalThis.picture = (id, color) => {
      const data = new Uint8Array(w * h * 4);
      for (let i = 0; i < data.length; i += 4) {
        const x = i / 4 % w;
        data[i] = Math.abs(x - w/2) < 3 ? 0 : color;
        data[i+3] = 255;
      }
      sendToPage('image', {id, format: 'rgba', width:w, height:h, data});
      sendToPage('place', {id, placement:1, cols:area.w, rows:area.h});
    };
    globalThis.show = (id, scale, serial, ready) => {
      const x = (scale-1)*area.w/2, y = (scale-1)*area.h/2;
      const plane = {id:String(id), owner:'doc', x,y, w:scale*area.w, h:scale*area.h, scale, min:.5, max:5, fit:1,
        ground:'#101010', serial, ready, tiles:[{id,x,y,w:area.w,h:area.h}]};
      sendToPage('touch', JSON.stringify({areas:[{...area, plane, rows:scale>1, columns:scale>1}]}));
    };
    globalThis.sample = (selector, terminal = false) => {
      const target = document.querySelector(selector);
      const pixels = target.getContext('2d').getImageData(terminal ? area.x*width : 0, (terminal ? area.y*height : 0)+h/2, w, 1).data;
      const red = Array.from({length:w}, (_, x) => pixels[4*x]);
      return {color:red[10], marker:red.findIndex(v=>v<32)};
    };
    picture(1, 142);
    show(1, 1, 0, true);
    return {x:rect.left+(area.x+area.w/2)*rect.width/cols, y:rect.top+(area.y+area.h/2)*rect.height/rows};
  });
  const fingers = (type, size) => session.send('Input.dispatchTouchEvent', {type, touchPoints: size ?
    [{x:mid.x-size,y:mid.y,id:1},{x:mid.x+size,y:mid.y,id:2}] : []});
  await fingers('touchStart', 32);
  for (const size of [38,46,54,64]) await fingers('touchMove', size);
  await page.waitForFunction(() => !document.querySelector('.plane').hidden && sample('.plane').color===142);
  assert.ok(await page.evaluate(() => gestures.every(g=>g.name==='look')));
  await fingers('touchEnd');
  await page.waitForFunction(() => gestures.some(g => g.name==='zoom-end'));
  const reports = await page.evaluate(() => gestures.filter(g => g.name!=='look'));
  assert.deepEqual(reports.map(g=>g.name), ['zoom','zoom-end']);
  assert.ok(Math.abs(reports[0].scale - 2) < .001 && reports[0].serial > 0);
  await page.evaluate(serial => {
    sendToPage('delete',{id:1,keepImage:false});
    show(2,2,serial-1,true);
    show(2,2,serial,true);
  }, reports[0].serial);
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  assert.equal(await page.evaluate(() => !document.querySelector('.plane').hidden && sample('.plane').color===142), true);
  await page.evaluate(serial => {show(2,2,serial,false);picture(2,214)}, reports[0].serial);
  await page.waitForFunction(() => sample('.plane').color===214);
  const transformed = await page.evaluate(() => sample('.plane'));
  await page.evaluate(serial => {
    const marks = [0x305,0x30d,0x30e,0x310,0x312,0x33d,0x33e,0x33f,0x346,0x34a,0x34b,0x34c,0x350,0x351,0x352,0x357,0x35b,0x363,0x364,0x365];
    let output='\x1b[?25l\x1b[38;2;0;0;2m';
    for (let y=0;y<20;y++) {
      output+='\x1b['+(6+y)+';5H';
      for (let x=0;x<20;x++) output+=String.fromCodePoint(0x10eeee,marks[y],marks[x]);
    }
    sendToPage('output',new TextEncoder().encode(output));
    show(2,2,serial,true);
  }, reports[0].serial);
  await page.waitForFunction(() => document.querySelector('.plane').hidden && sample('#images',true).color===214);
  const final = await page.evaluate(() => sample('#images',true));
  assert.ok(transformed.marker > 0 && Math.abs(transformed.marker-final.marker) <= 1, 'handoff moved the picture');

  // Cut the hosted link twice on the same page. One call must come back
  // without another device request. Stop in the second gap must win.
  await page.evaluate(() => {
    globalThis.opens = globalThis.stops = 0;
    globalThis.audioPackets = [];
    const track = {stop: () => stops++, addEventListener() {}};
    Object.defineProperty(navigator.mediaDevices, 'getUserMedia', {value: async () => {
      opens++;
      return {getTracks: () => [track], getAudioTracks: () => [track]};
    }});
    window.AudioContext = class {
      audioWorklet = {addModule:async () => {}};
      createMediaStreamSource() { return {connect() {}, disconnect() {}}; }
      async resume() {}
      async close() {}
    };
    window.AudioWorkletNode = class {
      constructor() { window.mic = this; }
      port = {postMessage() {}};
      connect() {}
      disconnect() {}
    };
    const original = crudeClient.connect;
    crudeClient.connect = options => {
      const {call, on} = options;
      if (!call) return original(options);
      globalThis.sendToPage = on;
      on('connected');
      on('sound', Uint8Array.of(6, ...call, 0, 0, 0, 0));
      return {event() {}, resize() {}, input() {}, close() {}, audio(m) { audioPackets.push(m); }};
    };
    sendToPage('sound', Uint8Array.of(1, 2, ...new Uint8Array(16).fill(17)));
  });
  await page.waitForFunction(() => window.mic?.port.onmessage);
  const lose = async () => {
    await page.evaluate(() => sendToPage('closed', {reason:'network'}));
    await page.waitForFunction(() => document.getElementById('card-title').innerText === 'Connection lost. Connecting again…');
    assert.deepEqual(await buttons(), ['End call']);
  };
  await lose();
  await page.evaluate(() => {
    mic.port.onmessage({data:{mic:new Int16Array(480).fill(9)}});
    window.dispatchEvent(new Event('online'));
  });
  await page.waitForSelector('#overlay', {hidden:true});
  assert.deepEqual(await page.evaluate(() => {
    mic.port.onmessage({data:{mic:new Int16Array(480).fill(10)}});
    return [opens, stops, audioPackets[0][0], audioPackets[1][13], audioPackets[2][13]];
  }), [1, 0, 5, 9, 10]);
  await lose();
  await page.click('#card-actions button');
  await page.evaluate(() => window.dispatchEvent(new Event('online')));
  await page.waitForFunction(() => document.querySelector('#overlay').hidden && stops===1);
  assert.equal(await page.evaluate(() => opens), 1, 'a stopped microphone came back');
  assert.equal(await page.$eval('#toast', e => e.textContent), 'The call ended.');

  // Private WebKit can store typed bytes but refuses a Blob in IndexedDB.
  // Hide the page, then reopen it without a live shell to draw a new frame.
  const save = async () => {
    await page.evaluate(() => {
      sendToPage('output', new TextEncoder().encode('\x1b[?1049h\x1b[2J\x1b[Hready'));
      return new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    });
    const saved = await page.evaluate(() => new Promise(resolve => {
      const put = IDBObjectStore.prototype.put;
      IDBObjectStore.prototype.put = function(value, key) {
        if (key === 'screen') {
          IDBObjectStore.prototype.put = put;
          if (value.picture instanceof Blob) {
            resolve('Blob');
            throw new DOMException('Cannot store a Blob');
          }
          this.transaction.addEventListener('complete', () => resolve(value.type));
        }
        return put.call(this, value, key);
      };
      sendToPage('output', new TextEncoder().encode('!'));
      queueMicrotask(() => document.dispatchEvent(new Event('visibilitychange')));
    }));
    assert.equal(saved, 'image/png');
  };
  await page.evaluate(() => { Object.defineProperty(document, 'hidden', {value: true}); });
  await save();
  // The host can leave the alternate screen before the exit event arrives.
  // A visibility change in that gap must not capture the primary screen.
  assert.equal(await page.evaluate(async () => {
    const toBlob = HTMLCanvasElement.prototype.toBlob;
    let captures = 0;
    HTMLCanvasElement.prototype.toBlob = function(...args) { captures++; toBlob.apply(this, args); };
    sendToPage('output', new TextEncoder().encode('\x1b[?1049l'));
    await Promise.resolve();
    document.dispatchEvent(new Event('visibilitychange'));
    HTMLCanvasElement.prototype.toBlob = toBlob;
    sendToPage('output', new TextEncoder().encode('\x1b[?1049h'));
    return captures;
  }), 0, 'saved the terminal after it left Crude');
  // A capture already encoding the previous frame must not undo Quit.
  await page.evaluate(async () => {
    const toBlob = HTMLCanvasElement.prototype.toBlob;
    const pending = new Promise(resolve => {
      HTMLCanvasElement.prototype.toBlob = function(cb, ...args) {
        HTMLCanvasElement.prototype.toBlob = toBlob;
        toBlob.call(this, blob => resolve(() => cb(blob)), ...args);
      };
    });
    sendToPage('output', new TextEncoder().encode(' delayed'));
    await Promise.resolve();
    document.dispatchEvent(new Event('visibilitychange'));
    globalThis.finishCapture = await pending;
    sendToPage('output', new TextEncoder().encode('\x1b[?1049l'));
    sendToPage('closed', {reason:'exited'});
  });
  await page.waitForFunction(() => document.querySelector('#card-title').innerText === 'Crude closed');
  assert.equal(await page.evaluate(() => sessionStorage.getItem('crude.open')), null);
  await page.waitForFunction(async () => {
    const db = await new Promise(resolve => { const r = indexedDB.open('crude'); r.onsuccess = () => resolve(r.result); });
    const r = db.transaction('device').objectStore('device').get('screen');
    db.close();
    return new Promise(resolve => { r.onsuccess = () => resolve(!r.result); });
  });
  await page.evaluate(() => {
    const put = IDBObjectStore.prototype.put;
    globalThis.latePictures = 0;
    IDBObjectStore.prototype.put = function(value, key) {
      if (key === 'screen') latePictures++;
      return put.call(this, value, key);
    };
    finishCapture();
  });
  await page.click('#card-actions button');
  await page.waitForSelector('#overlay', {hidden: true});
  assert.equal(await page.evaluate(() => latePictures), 0, 'a late capture undid Quit');
  await save();
  await page.evaluateOnNewDocument(() => {
    const observer = new MutationObserver(() => {
      const image = document.getElementById('last-screen');
      if (image && !image.hidden && image.naturalWidth) globalThis.restored = true;
    });
    observer.observe(document, {subtree:true, attributes:true, attributeFilter:['hidden']});
  });
  await page.reload({waitUntil:'domcontentloaded'});
  await page.waitForFunction(() => globalThis.restored);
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

// TestBrowserScrolling checks the pixel motion between terminal frames.
// These are frames of a small screen: a bar, content that scrolls, a round
// button that stands still over it, and a composer.
func TestBrowserScrolling(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" {
		t.Skip("set CRUDE_BROWSER_E2E=1 to check the page scripts with Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("TestBrowserScrolling needs Node 22 or later on PATH")
	}
	dir := t.TempDir()
	for _, name := range []string{"scroll.js", "pictures.js", "bars.js"} {
		source, err := os.ReadFile(filepath.Join("internal", "webpage", "static", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), source, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	module := filepath.Join(dir, "scroll.js")
	const script = `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
const {Ahead, Motion, SmoothScroll, cellKeys, changedRows, findFixed, findShift, scrollArea} = await import(pathToFileURL(process.argv[1]));
const cols = 20, rows = 16;
// screen draws the content from line top on, in rows 2 to 12.
const screen = (top, {button = false, same = false} = {}) => {
  const cells = [];
  for (let y = 0; y < rows; y++) for (let x = 0; x < cols; x++) {
    let text = ' ', ground = 1;
    const line = top + y - 2;
    if (y < 2) { text = 'Crude title bar    '[x] || ' '; ground = 2; }
    else if (y > 12) { text = 'Message the agent  '[x] || ' '; ground = 3; }
    else if (x < cols - 1) text = (same ? 'the same line' : 'line ' + line * 7919 % 1000 + ' text')[x] || ' ';
    if (button && y >= 9 && y < 11 && x >= 14 && x < 17) { text = y === 9 ? 'v' : ' '; ground = 9; }
    cells.push({codepoint: text.charCodeAt(0), bg_r: 0, bg_g: 0, bg_b: ground, fg_r: 200, fg_g: 0, fg_b: 0});
  }
  return cellKeys(cells, cols, rows);
};
// Crude names the part that scrolls. The smallest one under the finger wins.
const scrolls = [{x: 0, y: 2, w: 19, h: 11, offset: 60, max: 63}, {x: 4, y: 4, w: 6, h: 3, offset: 1, max: 1}];
const area = scrollArea(scrolls, {col: 1, row: 3});
assert.deepEqual([area.top, area.bottom, area.left, area.right, area.exact, area.max], [2, 13, 0, 19, true, 63]);
assert.equal(scrollArea(scrolls, {col: 5, row: 5}).top, 4);
assert.equal(scrollArea(scrolls, {col: 1, row: 2}), null);
assert.equal(scrollArea(undefined, {col: 1, row: 3}), null);
// The phone tree scrolls in three-row items. It must follow a slow finger
// even before the shell answers, without waiting for three separate asks.
const tree = new Motion(0, {}, {step: 3, offset: 15, max: 45});
tree.drag(-0.2);
assert.equal(tree.step(16), -3);
assert.equal(tree.shown, -0.2);
tree.drag(-2.75);
tree.step(32);
assert.equal(tree.shown, -2.75);
tree.drag(-1.25);
tree.step(48);
assert.equal(tree.shown, -1.25);
assert.ok(tree.asked < 0 && tree.asked % 3 === 0, 'lost the pending move on reversal');
tree.moved(tree.asked, 90);
tree.rest();
const back = tree.step(95);
if (back) tree.moved(back, 125);
assert.ok(tree.done && tree.shown === -1.25 && tree.at % 3 === 0);
// Catching a flick holds the precise pixel, even if a frame arrives late.
const caught = new Motion(0, {}, {step: 1, offset: 50, max: 100});
caught.drag(1.43);
caught.step(16);
caught.moved(caught.asked, 32);
caught.flick(0.06);
caught.step(48);
const held = caught.shown;
caught.halt();
caught.moved(caught.asked - caught.at, 65);
caught.step(80);
assert.equal(caught.shown, held);
// The state of a frame comes after it. The end of the content does not move
// with a state that is still old, or a flick goes on to an empty page.
const stale = {step: 3, offset: 0, max: 54};
const far = new Motion(0, {}, stale);
far.drag(9);
far.step(16);
far.moved(far.asked, 32);
far.bounds(stale);
far.flick(0.2);
assert.equal(far.end, 54);
far.bounds({...stale, offset: far.at, max: 30}); // fewer files now
assert.equal(far.end, 30);
// A delayed reply moves only the shell, not the picture. A late chunk of
// history renumbers current and buffered rows together, including on a turn.
const pos = {id: 'files', x: 0, y: 3, w: 20, h: 12, offset: 300, content: 900, step: 3};
const buffer = new Ahead({...pos, rows: [{first: 299, count: 2, ansi: 'first\r\nnext'}]});
const direct = new Motion(0, {}, pos);
buffer.bind(direct);
for (let t = 16; t <= 400; t += 16) {
  const row = t < 240 ? t / 16 : 29 - t / 16;
  direct.drag(row + 0.4);
  direct.step(t);
  assert.equal(direct.shown, row + 0.4);
}
buffer.update({...pos, offset: 342, moved: 30, rows: [{first: 329, count: 1, ansi: 'changed'}]});
buffer.bind(direct);
assert.equal(buffer.lines.get(-1), 'changed');
assert.equal(buffer.lines.get(0), 'next');
assert.equal(direct.at, 12);
assert.equal(direct.shown, 4.4);
direct.rest();
direct.step(432);
buffer.update({...pos, offset: 333});
buffer.bind(direct);
assert.ok(direct.done && direct.shown === 4.4);
// A finger on the last partial row can hit an item outside the terminal.
// A fixed control on top of it keeps its original coordinates.
const strip = Object.create(SmoothScroll.prototype);
Object.assign(strip, {motion: direct, buffer, area: scrollArea([pos], {col: 2, row: 5}), box: {hidden: false},
  fixed: [{left: 15, top: 10, right: 19, bottom: 15}]});
const hit = strip.press(1.2, 14.8);
assert.equal(Math.floor(hit.buffer.base + hit.row), 346);
assert.equal(hit.y, 14);
assert.equal(strip.press(16, 14.8), null);
assert.equal(strip.offset(16, 14.8), 0);
assert.equal(strip.press(1, 15), null);
// An old answer can name the very same offset during a reversal.
strip.serial = 0;
const away = strip.nextSerial(true), returned = strip.nextSerial(true);
buffer.update({...pos, offset: 333, serial: away});
assert.ok(strip.active, 'uncovered a stale frame while turning');
buffer.update({...pos, offset: 333, serial: returned});
assert.ok(!strip.active, 'the latest frame did not settle');
direct.grab(470);
direct.drag(0.1);
assert.equal(direct.shown, 4.5);
direct.drag(-999);
assert.equal(direct.shown, -330);
direct.drag(-998);
assert.equal(direct.shown, -329, 'turn around at a real edge');
buffer.update({...pos, offset: 600});
assert.equal(buffer.lines.size, 0, 'old rows were not pruned');
buffer.update({...pos, reset: true, rows: [{first: 300, count: 1, ansi: 'new'}]});
assert.equal(buffer.lines.size, 1);
// A very fast flick outruns an initial 48-row buffer on a slow link. Drag
// at full speed, then coast within the available rows until the reply.
for (const direction of [1, -1]) {
  const page = new Ahead({...pos, step: 1, rows: [{first: 252, count: 108, ansi: Array(108).fill('row').join('\r\n')}]});
  const fast = new Motion(0, {}, page.frame);
  page.bind(fast);
  fast.drag(direction * 30);
  assert.equal(fast.shown, direction * 30);
  fast.flick(direction * 0.35);
  for (let t = 16; t <= 448; t += 16) {
    fast.step(t);
    assert.ok(direction * fast.shown <= 48, 'a flick exposed missing rows at ' + t);
  }
  assert.ok(direction * fast.shown > 40, 'a flick stalled too early');
  fast.halt();
  const stopped = fast.shown;
  fast.step(464);
  assert.equal(fast.shown, stopped);
  assert.equal(fast.asked, Math.floor(stopped));
  // Rows whose pictures are still being decoded are not there yet.
  assert.equal(page.room(0, direction, 48), 48);
  page.waits = row => row === (direction > 0 ? page.frame.h + 20 : -21);
  assert.equal(page.room(0, direction, 48), 20, 'a glide went on to an empty page');
}
// Preparation yields to a press and resumes from current input, not a
// saved cursor into the old frame. A changed row also redraws both neighbours.
const events = new Map(), frames = new Map(), paintedRows = [];
let time = 0, number = 0;
Object.defineProperty(globalThis, 'performance', {value: {now: () => time}});
globalThis.requestAnimationFrame = fn => { frames.set(++number, fn); return number; };
globalThis.cancelAnimationFrame = id => frames.delete(id);
const frame = () => {
  const [id, fn] = frames.entries().next().value;
  frames.delete(id);
  fn(time);
};
const ctx = {drawImage() {}, fillRect() {}};
globalThis.document = {createElement: () => ({style: {}, append() {}, remove() {}, getContext: () => ctx})};
const view = {
  wrapper: {append() {}, addEventListener(name, fn) {events.set(name, fn);}},
  term: {cols: 20, rows: 16, options: {theme: {}}, renderer: {getCanvas: () => ({height: 256, width: 160, style: {}})}},
  metrics: () => ({height: 16}),
  renderRows(w, text) {
    time += 3;
    paintedRows.push(text);
    return {canvas: {width: w * 8, height: text.length * 16}, pictures: new Set()};
  },
};
const work = new SmoothScroll(view, assert.fail, new Map());
const drawn = () => paintedRows.splice(0).map(rows => rows.filter(Boolean).join(' '));
work.ahead({...pos, rows: [{first: 300, count: 4, ansi: 'a\r\nb\r\nc\r\nd'}]});
frame();
assert.deepEqual(drawn(), ['a b c d'], 'rows that follow each other need one drawing');
events.get('touchstart')({touches: [{}]});
work.ahead({...pos, rows: [{first: 301, count: 1, ansi: 'new'}]});
while (frames.size && time < 100) frame();
assert.deepEqual(drawn(), [], 'a press waits for rows that nobody sees');
events.get('touchend')({touches: []});
while (frames.size && time < 100) frame();
assert.deepEqual(drawn(), ['a new c d'], 'a changed row and its neighbours');
// A folder opens on a strip that shows: all rows on the screen change in the
// same frame, also under a finger. Rows around them can wait.
const list = (name) => ({...pos, rows: [{first: 280, count: 80, ansi: Array.from({length: 80}, (_, i) => name + i).join('\r\n')}]});
work.ahead(list('old'));
while (frames.size && time < 1000) frame();
work.box.hidden = false;
events.get('touchstart')({touches: [{}]});
drawn();
work.ahead(list('open'));
frame();
const now = new Set(drawn().flatMap(text => text.split(' ')));
for (let i = 20; i < 20 + pos.h; i++) assert.ok(now.has('open' + i), 'row ' + i + ' still shows the closed folder');
events.get('touchend')({touches: []});
work.box.hidden = true;
work.ahead({...pos, rows: [{first: 301, count: 1, ansi: 'never'}]});
work.ahead({id: ''});
assert.equal(frames.size, 0, 'old work survived a surface change');
// A throw can advance six rows before the next background drawing. The
// text is already here, but the tiles at the leading edge are still empty.
globalThis.window = {devicePixelRatio: 3};
const fling = new SmoothScroll(view, assert.fail, new Map());
fling.ahead(list('file'));
fling.motion = new Motion(0, {}, pos);
fling.buffer.bind(fling.motion);
fling.area = fling.surface;
fling.fixed = [];
fling.shape = JSON.stringify([fling.area, fling.fixed]);
fling.drawn = true;
fling.box.hidden = false;
fling.paintRows(Array.from({length: pos.h}, (_, i) => i));
fling.motion.flick(0.35);
fling.motion.step(18);
const leading = Math.ceil(fling.motion.shown + pos.h) - 1;
assert.ok(leading >= pos.h + 5);
let moved = false;
Object.defineProperty(fling.strip.style, 'transform', {set() {
  moved = true;
  for (let i = Math.floor(fling.motion.shown); i <= leading; i++) {
    assert.equal(fling.stale(i), false, 'the strip moved before file ' + i + ' was painted');
  }
}});
fling.place();
assert.ok(moved);
// Each move is found with its exact size and way, and never one that was not
// asked for. The rows are those that Crude named, or no row shows twice.
for (const n of [1, 2, 5, 7, -1, -3, -7]) {
  const found = findShift(screen(50), screen(50 + n), Math.sign(n) * 8, area);
  assert.equal(found?.shift, n);
  assert.deepEqual([found.top, found.bottom], [2, 13]);
}
assert.equal(findShift(screen(50), screen(50), 8, area), null);
assert.equal(findShift(screen(50), screen(53), -8, area)?.shift ?? null, null);
// Without a name the rows are found in the picture, not the bars.
const guess = findShift(screen(50), screen(53), 8);
assert.equal(guess.shift, 3);
assert.ok(guess.top >= 2 && guess.bottom <= 13, JSON.stringify(guess));
// The button is not part of the content that slides.
const before = screen(50, {button: true}), after = screen(52, {button: true});
const {boxes} = findFixed(before, after, 2, area);
assert.deepEqual(boxes, [{left: 14, top: 9, right: 17, bottom: 11}]);
// Only rows that came in, and those that the button covered, are drawn again.
const fresh = changedRows(screen(50), screen(53), 3, area, []);
assert.deepEqual(fresh, [{top: 9, bottom: 13}]);

// play runs a motion at 60 frames a second against a shell that answers a
// request after delay ms, in frames that are every ms apart. It returns the
// places of the picture.
const play = ({delay, every, flick = 0, drag = 0, limit = 1e9}) => {
  const m = new Motion(0), sent = [], shown = [];
  let asked = 0, next = 0;
  for (let now = 0; now < 6000 && !m.done; now += 16.7) {
    if (now < 200) m.drag(drag * now / 200);
    else if (m.phase === 'drag') flick ? m.flick(flick) : m.rest();
    const rows = m.step(now);
    if (rows) { asked += rows; sent.push([now + delay, asked]); }
    if (now >= next && sent.length && sent[0][0] <= now) {
      let to = 0;
      while (sent.length && sent[0][0] <= now) to = sent.shift()[1];
      to = Math.min(limit, to);
      if (to !== m.at) m.moved(to - m.at, now);
      asked = sent.length ? asked : m.asked;
      next = now + every;
    }
    shown.push(m.shown);
  }
  return {m, shown, steps: shown.slice(1).map((x, i) => x - shown[i])};
};
for (const link of [{delay: 30, every: 17}, {delay: 50, every: 50}, {delay: 180, every: 90}, {delay: 400, every: 120}]) {
  const name = JSON.stringify(link);
  // The last sample of this slow drag is at 183.7 ms. Keep that fraction.
  let run = play({...link, drag: 6});
  assert.ok(run.m.done, name + ': a drag did not come to rest');
  assert.ok(Math.abs(run.m.shown - 6 * 183.7 / 200) < 1e-8, name + ': rest at ' + run.m.shown);
  // A flick goes one way only, gets slower and stops on a row.
  run = play({...link, drag: 8, flick: 0.12});
  assert.ok(run.m.done && Number.isInteger(run.m.shown) && run.m.shown > 12, name + ': a flick ended at ' + run.m.shown);
  assert.ok(run.steps.every((d) => d > -0.6), name + ': the picture went back');
  // It slows down evenly to its end: no stop and go, and no last step to a row.
  const tail = run.steps.slice(-30);
  assert.ok(tail.every((d, i) => !i || d <= tail[i - 1] + 0.05), name + ': the end of a flick is uneven: ' + tail.map((d) => d.toFixed(2)));
  // It also never brakes hard before the end, which looks like a jolt.
  assert.ok(tail.every((d, i) => !i || d >= tail[i - 1] - 0.1), name + ': a flick brakes hard: ' + tail.map((d) => d.toFixed(2)));
  // No frame makes a jump: a step is never far from the one before it.
  const moving = run.steps.slice(run.steps.findIndex((d) => d > 0));
  const jerk = Math.max(...moving.slice(1).map((d, i) => Math.abs(d - moving[i])));
  assert.ok(jerk < 1.6, name + ': a jump of ' + jerk + ' rows between two frames');
}
// At the end of the content a flick stops there.
const end = play({delay: 40, every: 17, drag: 5, flick: 0.2, limit: 9});
assert.ok(end.m.done && end.m.shown === 9, 'the end is at 9, not ' + end.m.shown);
// Rows that still wait there come in at the speed of the flick, not at once.
const late = play({delay: 60, every: 45, drag: 8, flick: 0.35, limit: 60});
const speed = Math.max(...late.steps.map((d, i) => d - (late.steps[i - 1] ?? 0)));
assert.ok(late.m.done && late.m.shown === 60 && speed < 1.6, 'at the end the picture lurched by ' + speed + ' rows');
`
	if out, err := exec.Command(node, "--input-type=module", "-e", script, module).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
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
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"crude.js", "input.js", "pairing.js", "scroll.js", "pictures.js", "plane.js", "bars.js", "device.js", "sw.js", "downloads.js", "device-files.js", "helper-worker.js", "shell-worker.js"} {
		source, err := os.ReadFile(filepath.Join(static, name))
		if err != nil {
			t.Fatal(err)
		}
		module := filepath.Join(dir, name)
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
    if (moved && 'scroll' in moved) did.rows = moved.scroll;
    if (moved && 'columns' in moved) { did.columns = moved.columns; did.drags++; }
  }
  return {...did, axis: f.axis, ...f.end(up)};
};
// A real tap rolls. It stays a tap until something on the screen moved.
for (const slip of [[], [[4, 11, 60]], [[13, 3, 60]], [[-15, 4, 60]], [[3, 14, 80]], [[6, -12, 80]]]) {
  const did = touch(slip);
  assert.ok(did.tap && !did.drags && Math.abs(did.rows) < 1, 'a tap that slipped ' + JSON.stringify(slip) + ' did ' + JSON.stringify(did));
}
for (let d = 3; d <= 9; d++) {
  assert.ok(touch([[0, d, 60]]).tap && touch([[0, -d, 60]]).tap, 'rolling tap: ' + d);
}
// A drag keeps the content under the finger from its first row.
let did = touch([[2, -12, 30], [3, -31, 60], [4, -62, 90]], 200);
assert.ok(!did.tap && Math.abs(did.rows - 62 / 15.27) < 1e-9 && did.vy === 0, JSON.stringify(did));
did = touch([[2, -40, 30], [3, -20, 60]]);
assert.ok(Math.abs(did.rows - 20 / 15.27) < 1e-9, 'the content did not come back with the finger: ' + did.rows);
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
	if out, err := exec.Command(node, "--input-type=module", "-e", keys, filepath.Join(dir, "input.js")).CombinedOutput(); err != nil {
		t.Fatalf("input.js: %v\n%s", err, out)
	}

	// The old browser sent every movement of a pinch to the shell. A plane
	// follows the fingers locally, even while the last layout is in flight.
	plane := `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
const {Plane, transform, report, bounded, rowIn} = await import(pathToFileURL(process.argv[1]));
const close = (x, y) => assert.ok(Math.abs(x - y) < 1e-8, x + ' != ' + y);
const source = {owner:'paper', id:'one', scale:1, fit:1, min:0.5, max:5, w:40, h:300, x:0, y:52, ready:true,
  tiles:[{id:1, x:0, y:40, w:40, h:60}], fixed:[{x:3, y:5, w:2, h:1}]};
const area = {x:2, y:4, w:40, h:40, plane:source};
const start = {x:15.13, y:12.9}, now = {x:17.2, y:7.7};
const shown = transform(source, start, now, 2.3);
close((source.x+start.x)*2.3-shown.x, now.x);
close((source.y+start.y)*2.3-shown.y, now.y);
const command = report(area, source, shown, start);
assert.deepEqual([command.x, command.y], [17,16]);
close(command.at[0], 17.13); close(command.at[1], 16.9);
close(command.columns, now.x-start.x); close(command.rows, now.y-start.y);
const past = {...shown, x:-10};
const stretched = bounded(source, area, past, true);
assert.ok(stretched.x < 0 && stretched.x > -10);
assert.equal(bounded(source, area, past, false).x, 0);
assert.equal(bounded({...source,free:true}, area, past, true).x, -10);
const small = {...source,actual:3,imageW:20,imageH:10,h:40};
assert.deepEqual(bounded(small, area, {x:9, y:8, scale:1}, false), {x:0, y:0, scale:1});
// Pages grow with a zoom, the space between them does not. A place on a page
// is found on the same page of the other size.
const small3 = {h: 34, pages: [{page: 4, y: 1, h: 10}, {page: 5, y: 12, h: 10}, {page: 6, y: 23, h: 10}]};
const large3 = {h: 94, pages: [{page: 4, y: 1, h: 30}, {page: 5, y: 32, h: 30}, {page: 6, y: 63, h: 30}]};
close(rowIn(small3, large3, 63 + 15), 23 + 5);
close(rowIn(large3, small3, 12 + 7), 32 + 21);
close(rowIn(small3, large3, 62.25), 22.25);
close(rowIn({h: 10}, {h: 20}, 6), 3);
// A deterministic animation clock also checks the actual gesture lifecycle.
let clock = 0, id = 0, closed = 0;
const queue = new Map(), events = [], draws = [], holes = [];
Object.defineProperty(globalThis, 'performance', {value: {now: () => clock}});
globalThis.requestAnimationFrame = fn => {queue.set(++id, fn);return id;};
globalThis.cancelAnimationFrame = id => queue.delete(id);
const frame = ms => { clock+=ms;const batch=[...queue.values()];queue.clear();for(const f of batch)f(clock); };
const ctx = {globalAlpha:1,fillRect(){},clearRect(...r){holes.push(r)},drawImage(img,...rect){draws.push([img.id,...rect])}};
const element = {style:{},width:460,height:980,setAttribute(){},getContext:()=>ctx,getBoundingClientRect:()=>({left:0,top:0})};
globalThis.document = {createElement:()=>({...element,style:{}})};
const old = {id:1,close(){closed++}}, images = new Map([[1,{bitmap:old}]]);
const view = {metrics:()=>({width:10,height:20}),wrapper:{append(){},getBoundingClientRect:element.getBoundingClientRect},
  term:{renderer:{getCanvas:()=>element},cols:46,rows:49},scroller:{takePlane:()=>null},images:{images},placeGrips(){},
  touchState:{areas:[area]},host:{viewerEvent(name,json){events.push({...JSON.parse(json),clock})}}};
const plane = new Plane(view);
const point = (x,y) => ({clientX:x,clientY:y});
assert.equal(plane.at(34,105), null, 'fixed button intercepted');
plane.begin(area,[point(120,380),point(280,380)],clock);
for(let i=1;i<=16;i++){plane.move([point(120-5*i,380),point(280+5*i,380)],clock);frame(16)}
assert.ok(!plane.canvas.hidden && draws.length && holes.length);
assert.ok(events.every(e=>e.name==='look') && events.length <= 3);
plane.lift([point(360,380)],clock);
const zoomAt = plane.pose;
plane.move([point(345,360)],clock+20);frame(20);
close(plane.pose.x, zoomAt.x+1.5);close(plane.pose.y, zoomAt.y+1);
plane.lift([],clock+90);
assert.deepEqual(events.filter(e=>e.name!=='look').map(e=>e.name),['zoom','zoom-end']);
assert.equal(events.at(-2).scale, 2);
plane.retire(old); images.delete(1);
const next={...source,id:'two',serial:1,scale:2,w:80,h:600,x:20,y:120,tiles:[{id:2,x:20,y:120,w:40,h:40}]};
plane.update([{...area,plane:next}]);frame(130);frame(16);
assert.ok(plane.active && closed===0 && draws.at(-1)[0]===1, 'blank while waiting for the new bitmap');
images.set(2,{bitmap:{id:2}});plane.wake();frame(16);
assert.deepEqual(draws.at(-1),[2,0,0,400,800]);
frame(16);
assert.ok(!plane.active && plane.canvas.hidden && closed===1);
// A throw is local until another press catches it. A new pinch can use
// that exact place before any reply, even if an old layout arrives.
const large = {...area, plane:next, columns:true, rows:true};
events.length = 0;
plane.begin(large, [point(200,380)], clock);
plane.move([point(160,350)], clock+16); frame(16);
plane.lift([], clock); frame(48);
assert.ok(plane.animation && events.every(e => e.name === 'look'));
const held = plane.pose;
assert.ok(plane.halt());
assert.equal(events.at(-2).name, 'pan');
assert.equal(events.at(-1).name, 'pan-end');
assert.equal(events.at(-1).rows, undefined);
plane.begin(large, [point(110,320),point(270,320)], clock);
close(plane.pose.x, held.x); close(plane.pose.y, held.y);
plane.move([point(90,320),point(290,320)], clock+16); frame(16);
plane.lift([], clock+90);
assert.equal(events.at(-2).scale, 1.25);
assert.equal(events.at(-2).serial, 3);
plane.update([large]); frame(150);
assert.ok(plane.active, 'the first reply uncovered a later gesture');
plane.update([{...large, plane:{...next,owner:'another document'}}]);
assert.ok(!plane.active && !queue.size);
// A double tap zooms a photo to at least its original resolution. A free
// scene follows both fingers, then fades to the new perspective, no throw.
const photo = {...area,plane:{...small,y:0,tiles:next.tiles}};
plane.tap(photo, 180, 300, assert.fail);
plane.tap(photo, 180, 300, assert.fail);
frame(100);
assert.ok(plane.pose.scale > 1 && plane.pose.scale < small.actual);
frame(100);
assert.equal(events.at(-2).scale, small.actual);
plane.reset();
const scene = {...area, plane:{...source,free:true,y:0,h:40,tiles:[{id:2,x:0,y:0,w:40,h:40}]}};
plane.begin(scene, [point(110,320),point(270,320)],clock);
plane.move([point(160,420),point(320,420)],clock+16); frame(16);
assert.deepEqual(plane.pose,{x:-5,y:-5,scale:1});
plane.lift([point(160,420)],clock);
assert.equal(events.at(-2).name,'zoom');
assert.ok(!plane.tracking && !plane.animation);
images.set(3,{bitmap:{id:3}});
const fades = [];
ctx.drawImage = img => {if (img.id === 3) fades.push(ctx.globalAlpha)};
plane.update([{...scene,plane:{...scene.plane,id:'scene2',serial:plane.serial,tiles:[{id:3,x:0,y:0,w:40,h:40}]}}]);
frame(16); frame(40); frame(40); frame(16);
assert.deepEqual(fades.slice(0,3),[0,0.5,1]);
assert.equal(plane.active,false);
// A throw passes the sharp tiles. The small pictures of the pages fill the
// place, below everything, and never pass for the finished view.
const seen = [];
ctx.drawImage = img => seen.push(img.id);
images.set(7,{bitmap:{id:7}});images.set(8,{bitmap:{id:8}});images.set(9,{bitmap:{id:9}});
const page = {id:7,x:0,y:0,w:40,h:300,soft:true}, top = source.y;
const far = {...area, plane:{...source,ready:true,serial:plane.serial,tiles:[page,{id:8,x:0,y:top,w:40,h:40}]}};
plane.begin(far, [point(200,380)], clock);
frame(16);
assert.deepEqual(seen, [7,8]);
plane.pose = {...plane.pose, y:top+100}; seen.length = 0;
plane.wake(); frame(16);
assert.deepEqual(seen, [7], 'an empty place after a throw');
plane.lift([], clock+90);
const later = {...far.plane, id:'later', serial:plane.serial, y:top+100, tiles:[page,{id:10,x:0,y:top+100,w:40,h:40}]};
plane.update([{...far,plane:later}]); seen.length = 0;
frame(200); frame(16); frame(16);
assert.ok(plane.active && !seen.includes(10), 'a soft page passed for the sharp one');
images.set(10,{bitmap:{id:10}}); seen.length = 0; plane.wake(); frame(16);
assert.ok(seen.indexOf(10) > seen.lastIndexOf(7), 'a soft page covers the sharp one');
frame(16);
assert.ok(!plane.active);

`
	if out, err := exec.Command(node, "--input-type=module", "-e", plane, filepath.Join(dir, "plane.js")).CombinedOutput(); err != nil {
		t.Fatalf("plane.js: %v\n%s", err, out)
	}

	// The shell on the device asks a helper for drawings. Go reads its answers,
	// and a BigInt among them would end the shell.
	helper := `import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import vm from 'node:vm';
// Two exports: f() is the i64 -1, and g(n) is the i32 n.
const module = Uint8Array.from([0,97,115,109,1,0,0,0, 1,10,2,96,0,1,126,96,1,127,1,127, 3,3,2,0,1,
  7,9,2,1,102,0,0,1,103,0,1, 10,11,2,4,0,66,127,11,4,0,32,0,11]);
const answers = new Map();
let listen;
const scope = {WebAssembly: {compileStreaming: async () => WebAssembly.compile(module), instantiate: WebAssembly.instantiate},
  Uint8Array, Uint8ClampedArray, Map, DataView, ArrayBuffer, Number, BigInt, String, Error, Promise, importScripts() {},
  crudeDownloads: {load: async () => ({})}, addEventListener(_, fn) { listen = fn; },
  postMessage([ticket, error, result]) { answers.set(ticket, {error, result}); }};
vm.runInNewContext(readFileSync(process.argv[1], 'utf8'), scope);
const call = async (ticket, name, ...args) => { await listen({data: [ticket, name, args]}); return answers.get(ticket); };
await call(1, 'open', 7, 'x.wasm');
assert.deepEqual(await call(2, 'call', 7, 'f', []), {error: null, result: '18446744073709551615'});
assert.deepEqual(await call(3, 'call', 7, 'g', [-1n]), {error: null, result: '4294967295'});
assert.deepEqual(await call(4, 'call', 7, 'g', [41n]), {error: null, result: '41'});
assert.equal((await call(5, 'call', 7, 'missing', [])).error, 'no export');
`
	if out, err := exec.Command(node, "--input-type=module", "-e", helper, filepath.Join(dir, "helper-worker.js")).CombinedOutput(); err != nil {
		t.Fatalf("helper-worker.js: %v\n%s", err, out)
	}

	// Adjacent Kitty placeholders share a draw, including across rows. The
	// picture can decode or be replaced without any change to the terminal.
	pictures := `import assert from 'node:assert/strict';
import {pathToFileURL} from 'node:url';
const {paintPictures, PictureRows, PLACEHOLDER} = await import(pathToFileURL(process.argv[1]));
const marks = new Map([[101, 0], [102, 1], [103, 2]]);
const cells = Array.from({length: 12}, (_, i) => ({codepoint: PLACEHOLDER, fg_b: i % 4 < 2 ? 1 : 2}));
let reads = 0;
const term = {cols: 4, rows: 3, renderer: {}, wasmTerm: {getGrapheme(y, x) {
  reads++;
  return x % 2 ? [PLACEHOLDER] : [PLACEHOLDER, 101 + y, 101];
}}};
let calls = [], saves = 0;
const ctx = {beginPath() {}, clearRect() {}, fillRect() {}, rect() {}, clip() {},
  save() { saves++; }, restore() { saves--; }, drawImage(bitmap) { calls.push(bitmap); }};
const images = new Map(), placements = new Map();
for (const id of [1, 2]) {
  images.set(id, {bitmap: 'image' + id, width: 20, height: 60});
  placements.set(id, new Map([[0, {cols: 2, rows: 3}]]));
}
const layer = {view: {term}, canvas: {width: 40, height: 60}, images, placements, ctx};
const check = (expected, dirty) => {
  calls = [];
  paintPictures(layer, cells, 10, 20, marks, dirty);
  assert.deepEqual(calls, expected);
  assert.equal(saves, 0);
};
check(['image1', 'image2']);
check([]);
reads = 0;
images.get(2).bitmap = 'replacement';
check(['replacement'], new Set());
assert.equal(reads, 0, 'a decoded picture read the same cells again');
check([], new Set([1]));
assert.equal(reads, 4, 'one changed row reread the entire page');
placements.get(1).set(0, {cols: 3, rows: 3});
check(['image1']);
term.renderer.cover = {area: {top: 0, bottom: 3, left: 0, right: 4}, holes: []};
check([]);
term.renderer.cover.holes.push({top: 1, bottom: 2});
check(['image1', 'replacement']);
term.renderer.cover = null;
check(['image1', 'replacement']);
// Other pictures take the place of these, but are still being decoded: the
// ones before them stay, without a blank frame, until each is there.
let cleared = [];
ctx.fillRect = () => cleared.push('fill');
for (const cell of cells) cell.fg_b += 2;
images.set(3, {bitmap: null, width: 20, height: 60});
check([], new Set([0, 1, 2]));
placements.set(3, new Map([[0, {cols: 2, rows: 3}]])).set(4, new Map([[0, {cols: 2, rows: 3}]]));
images.set(4, {bitmap: 'image4', width: 20, height: 60});
check(['image4']);
assert.equal(cleared.length, 1, 'a picture that is not there yet cleared its place');
images.get(3).bitmap = 'image3';
check(['image3']);
for (const cell of cells) cell.fg_b -= 2;
check(['image1', 'replacement'], new Set([0, 1, 2]));
// A rotating scene can arrive a few rows at a time. The old resource
// is already gone, and neither the split nor the rejoined picture has
// the same bounds as the one in the preceding frame.
cleared = [];
let clips = [];
ctx.rect = (...box) => clips.push(box);
images.delete(1);
images.get(3).bitmap = null;
cells[0].fg_b = cells[1].fg_b = 3;
check([], new Set([0]));
assert.equal(cleared.length, 0, 'a partial update blanked the rotating scene');
assert.ok(clips.some(([x,y,w,h]) => x === 0 && y === 20 && w === 20 && h === 40), 'lost the lower rows');
for (const i of [4, 5, 8, 9]) cells[i].fg_b = 3;
check([], new Set([1, 2]));
assert.equal(cleared.length, 0, 'a rejoined picture blanked the rotating scene');
images.get(3).bitmap = 'sharp';
check(['sharp'], new Set());
images.set(1, {bitmap: 'image1', width: 20, height: 60});
for (const i of [0, 1, 4, 5, 8, 9]) cells[i].fg_b = 1;
check(['image1']);
ctx.fillRect = () => {};
// A picture-only row can be refreshed without another parse. A mixed row
// must go through the normal text and icon renderer.
const parser = {cols: 4, write() {}, update() {}, getViewport: () => cells.slice(0, 4),
  getGrapheme: term.wasmTerm.getGrapheme, free() { this.freed = true; }};
const reader = new PictureRows({term: {ghostty: {createTerminal: () => parser}, buildWasmConfig() {}}, images: layer}, marks);
const text = String.fromCodePoint(PLACEHOLDER).repeat(4);
ctx.translate = () => {};
const parts = reader.read(4, text);
// A part whose picture is not there yet leaves what the row showed before.
let fills = 0;
ctx.fillRect = () => { fills++; };
images.get(2).bitmap = null;
assert.equal(reader.paint(ctx, parts, 0, 0, 10, 20), false, 'a row without all of its pictures');
assert.equal(fills, 2);
assert.equal(reader.paint(ctx, parts, 0, 0, 10, 20, {whole: false}), false);
assert.equal(reader.paint(ctx, parts, 0, 0, 10, 20, {whole: true}), true);
assert.equal(fills, 4, 'a missing picture cleared the one before it');
images.get(2).bitmap = 'replacement';
assert.equal(reader.paint(ctx, parts, 0, 0, 10, 20, {whole: false}), true);
ctx.fillRect = () => {};
reads = 0;
calls = [];
reader.paint(ctx, parts, 0, 0, 10, 20);
images.get(1).bitmap = 'new';
reader.paint(ctx, parts, 0, 0, 10, 20);
assert.equal(reads, 0);
assert.deepEqual(calls, ['image1', 'replacement', 'new', 'replacement']);
cells[2].codepoint = 65;
assert.equal(reader.read(4, text), null);
// At the right margin Ghostty can return the last cell's marks on its
// neighbour. A bare continuation inherits the high byte as well as row.
cells[2].codepoint = PLACEHOLDER;
parser.getGrapheme = (_, x) => x === 2 ? [PLACEHOLDER, 101, 101, 102, 101, 102, 102] : [PLACEHOLDER];
const right = reader.read(4, text);
assert.equal(right.length, 2, 'the last column of the picture was lost');
assert.equal(right[1].id, 0x1000002);
assert.equal(right[1].w, 2);
reader.clear();
assert.ok(parser.freed);

`
	if out, err := exec.Command(node, "--input-type=module", "-e", pictures, filepath.Join(dir, "pictures.js")).CombinedOutput(); err != nil {
		t.Fatalf("pictures.js: %v\n%s", err, out)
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
	out, err := exec.Command(node, "--input-type=module", "-e", script, filepath.Join(dir, "pairing.js"), string(input)).CombinedOutput()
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

// TestBrowserPhoneKeys checks the keys that a phone keyboard sends without
// KeyboardEvent.code: the page once dropped its arrows, Esc, Tab and Ctrl
// chords.
func TestBrowserPhoneKeys(t *testing.T) {
	if os.Getenv("CRUDE_BROWSER_E2E") != "1" {
		t.Skip("set CRUDE_BROWSER_E2E=1 to check the page's terminal with Node")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("TestBrowserPhoneKeys needs Node 22 or later on PATH")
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
const {Ghostty, InputHandler} = await import(pathToFileURL(process.argv[1]));
const listeners = {};
const page = {addEventListener: (type, listener) => { listeners[type] = listener; }, removeEventListener() {}};
let sent = '';
new InputHandler(await Ghostty.load(), page, data => { sent += data; }, () => {}, undefined, undefined, () => false);
const press = (key, mods = {}) => {
  sent = '';
  let taken = false;
  listeners.keydown({key, code: '', keyCode: 0, ...mods, preventDefault: () => { taken = true; }, stopPropagation() {}});
  return [sent, taken];
};
for (const [key, want] of [
  ['ArrowUp', '\x1b[A'], ['ArrowDown', '\x1b[B'], ['ArrowRight', '\x1b[C'], ['ArrowLeft', '\x1b[D'],
  ['Home', '\x1b[H'], ['End', '\x1b[F'], ['Delete', '\x1b[3~'], ['PageUp', '\x1b[5~'],
  ['Escape', '\x1b'], ['Tab', '\t'], ['Enter', '\r'], ['Backspace', '\x7f'], ['a', 'a'],
]) {
  assert.deepEqual(press(key), [want, true], key);
}
assert.deepEqual(press('c', {ctrlKey: true}), ['\x03', true]);
assert.deepEqual(press('b', {altKey: true}), ['\x1bb', true]);
// The browser pastes: the key is left to it.
assert.deepEqual(press('v', {ctrlKey: true}), ['', false]);
// A key that names nothing is left to the text field.
assert.deepEqual(press('Unidentified'), ['', false]);`
	if out, err := exec.Command(node, "--input-type=module", "-e", script, module).CombinedOutput(); err != nil {
		t.Fatalf("ghostty-web.js: %v\n%s", err, out)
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
// A strip hides only the text inside its clip, never its fixed controls or
// neighboring rows. The model still receives text under the strip.
const cover = {left: 0, right: 40, top: 3, bottom: 30};
renderer.setCover(term, cover, [{left: 5, right: 11, top: 11, bottom: 13}]);
term.write('\x1b[10;4Hhidden\x1b[12;6Hfixed\x1b[2;4Hbar\x1b[10;42Hedge');
const covered = draw();
assert.ok(!covered.texts.includes('hidden') && covered.texts.includes('fixed') && covered.texts.includes('bar') && covered.texts.includes('edge'), covered.texts);
const painted = () => calls.filter(([name]) => name === 'fillText').map(([, text]) => text).join('');
calls = [];
renderer.setCover(term, {...cover, top: 10}, []);
assert.ok(painted().includes('hidden'), 'the new clip exposed stale text');
term.write('\x1b[20;4Hchanged');
draw();
renderer.setCover(term, null);
assert.ok(painted().includes('changed'), 'removing the strip left a hole');
renderer.setCover(term, cover, []);
term.resize(cols, rows - 1);
assert.ok(draw(true).texts.includes('changed'), 'a resize kept the old clip');
renderer.setCover(term, cover, []);
const next = ghostty.createTerminal(cols, rows - 1, {});
next.write('\x1b[20;4Hnew');
calls = [];
renderer.render(next, true);
assert.ok(painted().includes('new'), 'a replacement terminal inherited the clip');
// A page full of Kitty placeholders is not text. Only the image layer
// should ask for the combining marks; the next text cell must still draw.
const cell = String.fromCodePoint(0x10eeee, 0x305, 0x305, 0x305);
const page = ghostty.createTerminal(cols, rows, {});
page.write('\x1b[?25l\x1b[48;2;13;17;23m' + Array(rows).fill(cell.repeat(cols - 1) + 'X').join('\r\n'));
let lookups = 0;
const grapheme = page.getGrapheme;
page.getGrapheme = function(...args) { lookups++; return grapheme.apply(this, args); };
renderer.resize(cols, rows);
calls = [];
renderer.render(page, true);
assert.equal(lookups, 0, 'the text renderer shaped Kitty placeholders');
assert.equal(painted(), 'X'.repeat(rows));
assert.equal(renderer.frame.cells[0].codepoint, 0x10eeee);
assert.equal(renderer.frame.rows.size, rows);
assert.ok(calls.filter(([k]) => k === 'fillRect').length <= 2 * rows, 'image backgrounds were not grouped');
page.write('\x1b[18;1Hchanged');
renderer.render(page);
assert.ok(renderer.frame.rows.has(17) && !renderer.frame.rows.has(1), 'image layer received unrelated rows');
page.free();
next.free();
term.free();

// A reconnect replaces a terminal in the same WASM instance. On rotation
// even an empty screen can get a different page. Neither path may print
// anything before a write, or add characters around the next partial line.
const sizes = [[80, 24], [45, 41], [94, 15], [45, 41], [151, 45], [80, 24]];
const rowText = cells => cells.map(c => String.fromCodePoint(c.codepoint || 32)).join('').trimEnd();
const lines = t => {
  const history = Array.from({length: t.getScrollbackLength()}, (_, i) => rowText(t.getScrollbackLine(i)));
  const screen = Array.from({length: t.rows}, (_, i) => rowText(t.getLine(i)));
  return [...history, ...screen];
};
for (let cycle = 0; cycle < 4; cycle++) {
  const fresh = ghostty.createTerminal(80, 24, {scrollbackLimit: 5000});
  for (const [w, h] of sizes) {
    fresh.resize(w, h);
    renderer.resize(w, h);
    calls = [];
    renderer.render(fresh, true);
    assert.equal(painted().trim().length, 0, 'a blank ' + w + ' by ' + h + ' screen painted text');
    assert.ok(lines(fresh).every(line => line === ''), 'a blank screen contained text');
  }
  // The shell occupies the alternate screen. Quit must return to the
  // original empty grid even when the device rotated in the meantime.
  fresh.write('\x1b[?1049h\x1b[2J\x1b[Hactive');
  for (const [w, h] of sizes) {
    fresh.resize(w, h);
    assert.deepEqual(lines(fresh).filter(Boolean), ['active']);
  }
  fresh.write('\x1b[?1049l');
  assert.ok(lines(fresh).every(line => line === ''), 'Quit exposed text on the primary grid');
  fresh.write('Field-Notes');
  for (const [w, h] of sizes) {
    fresh.resize(w, h);
    assert.deepEqual(lines(fresh).filter(Boolean), ['Field-Notes'], 'a resize changed the first line');
  }
  const log = Array.from({length: 72}, (_, i) => 'change ' + i);
  fresh.write('\r\n' + log.join('\r\n'));
  for (const [w, h] of sizes) {
    fresh.resize(w, h);
    assert.equal(fresh.getScrollbackLength(), log.length + 1 - h);
    assert.deepEqual(lines(fresh), ['Field-Notes', ...log], 'a resize changed the scrollback or the visible rows');
  }
  fresh.free();
}
`
	if out, err := exec.Command(node, "--input-type=module", "-e", script, module).CombinedOutput(); err != nil {
		t.Fatalf("terminal frames: %v\n%s", err, out)
	}
}
