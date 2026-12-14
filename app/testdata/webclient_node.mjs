// Runs Crude's browser client (the Go WebAssembly build of
// app/internal/webclient) in Node instead of a page, for
// TestBrowserClientEndToEnd. Node has the same WebSocket, WebCrypto and
// WebAssembly that the client uses in a browser. The terminal is the
// vendored ghostty-web, the same build the page uses, with its own
// WebAssembly terminal core; only the canvas and the DOM around it are
// missing. Like the page, the harness writes the client's output into the
// terminal and sends the terminal's answers (cursor reports and the like)
// back as input.
//
// Commands arrive as JSON lines on stdin; every client event leaves as one
// JSON line on stdout, with byte arrays in base64.
//
//	node webclient_node.mjs wasm_exec.js crude.wasm ghostty-web.js
import { readFileSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';
import vm from 'node:vm';

const [loader, wasmFile, ghosttyFile] = process.argv.slice(2);
vm.runInThisContext(readFileSync(loader, 'utf8'), { filename: loader });

// ghostty-web reads its embedded WebAssembly through self, as in a page.
globalThis.self ??= globalThis;
const { Ghostty, CellFlags } = await import(pathToFileURL(ghosttyFile).href);
const ghostty = await Ghostty.load();

const say = (value) => process.stdout.write(JSON.stringify(value) + '\n');
const toBase64 = (bytes) => Buffer.from(bytes).toString('base64');
const plain = (data) => {
  if (data instanceof Uint8Array) return { base64: toBase64(data) };
  if (data === null || typeof data !== 'object') return data;
  const out = Array.isArray(data) ? [] : {};
  for (const [key, value] of Object.entries(data)) out[key] = plain(value);
  return out;
};

// screen returns the visible rows as text, and the text of bold cells.
const screen = (term) => {
  const lines = [];
  let bold = '';
  for (let row = 0; row < term.rows; row++) {
    let line = '';
    for (const cell of term.getLine(row) ?? []) {
      if (cell.width === 0) continue;
      const text = cell.codepoint ? String.fromCodePoint(cell.codepoint) : ' ';
      line += text;
      if (cell.flags & CellFlags.BOLD) bold += text;
    }
    lines.push(line.trimEnd());
  }
  return { lines, bold, cursor: term.getCursor() };
};

const ready = new Promise((resolve) => { globalThis.crudeClientReady = resolve; });
const go = new globalThis.Go();
const { instance } = await WebAssembly.instantiate(readFileSync(wasmFile), go.importObject);
go.run(instance);
await ready;
say({ event: 'ready', data: globalThis.crudeClient.streamVersion });

let handle = null;
let last = null;
let term = null;
const encoder = new TextEncoder();
const onEvent = (type, data) => {
  if (type === 'output' && term) {
    term.write(data);
    for (let answer; (answer = term.readResponse()); ) handle?.input(encoder.encode(answer));
  }
  say({ event: type, data: plain(data) });
};

for await (const line of createInterface({ input: process.stdin })) {
  const command = JSON.parse(line);
  switch (command.op) {
    case 'connect': {
      const options = { ...command.options, on: onEvent };
      if (command.options.seed) options.seed = new Uint8Array(Buffer.from(command.options.seed, 'base64'));
      term?.free();
      term = ghostty.createTerminal(options.cols, options.rows);
      handle = globalThis.crudeClient.connect(options);
      break;
    }
    case 'answer': handle.answer(command.match); break;
    case 'input': handle.input(new Uint8Array(Buffer.from(command.data, 'base64'))); break;
    case 'resize':
      term.resize(command.size.cols, command.size.rows);
      handle.resize(command.size);
      break;
    case 'event': handle.event(command.kind, command.key); break;
    case 'screen': say({ event: 'screen', data: screen(term) }); break;
    case 'close': handle.close(); last = handle; handle = null; break;
    // A page may still press a button of a closed handle; that must do
    // nothing rather than stop the client.
    case 'late': last.answer(true); last.input(new Uint8Array([1])); last.resize({ cols: 1, rows: 1 }); last.close(); break;
    case 'exit': process.exit(0);
  }
}
