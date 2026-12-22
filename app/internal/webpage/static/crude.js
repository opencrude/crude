// Crude's browser client. The Go WebAssembly client (crude.wasm) holds the
// device identity, the end-to-end link and the terminal stream; this module
// draws the terminal with ghostty-web and connects it to the browser: touch,
// mouse, keyboard helpers, Kitty images, notifications, the clipboard and the
// pairing screens.

import { FileOffer, fitGrid, gridPoint, softKey } from './input.js';
import { init, Terminal } from './ghostty-web.js';
import { pairingFingerprint, socketURL } from './pairing.js';

// Kitty Unicode placeholder cells: U+10EEEE followed by row, column and
// high-byte diacritics from this table (rowcolumn-diacritics.txt). A Go test
// checks it against the table Crude's renderer uses.
const PLACEHOLDER = 0x10eeee;
const DIACRITICS = [
  0x305, 0x30d, 0x30e, 0x310, 0x312, 0x33d, 0x33e, 0x33f, 0x346, 0x34a, 0x34b, 0x34c,
  0x350, 0x351, 0x352, 0x357, 0x35b, 0x363, 0x364, 0x365, 0x366, 0x367, 0x368, 0x369,
  0x36a, 0x36b, 0x36c, 0x36d, 0x36e, 0x36f, 0x483, 0x484, 0x485, 0x486, 0x487, 0x592,
  0x593, 0x594, 0x595, 0x597, 0x598, 0x599, 0x59c, 0x59d, 0x59e, 0x59f, 0x5a0, 0x5a1,
  0x5a8, 0x5a9, 0x5ab, 0x5ac, 0x5af, 0x5c4, 0x610, 0x611, 0x612, 0x613, 0x614, 0x615,
  0x616, 0x617, 0x657, 0x658, 0x659, 0x65a, 0x65b, 0x65d, 0x65e, 0x6d6, 0x6d7, 0x6d8,
  0x6d9, 0x6da, 0x6db, 0x6dc, 0x6df, 0x6e0, 0x6e1, 0x6e2, 0x6e4, 0x6e7, 0x6e8, 0x6eb,
  0x6ec, 0x730, 0x732, 0x733, 0x735, 0x736, 0x73a, 0x73d, 0x73f, 0x740, 0x741, 0x743,
  0x745, 0x747, 0x749, 0x74a, 0x7eb, 0x7ec, 0x7ed, 0x7ee, 0x7ef, 0x7f0, 0x7f1, 0x7f3,
  0x816, 0x817, 0x818, 0x819, 0x81b, 0x81c, 0x81d, 0x81e, 0x81f, 0x820, 0x821, 0x822,
  0x823, 0x825, 0x826, 0x827, 0x829, 0x82a, 0x82b, 0x82c, 0x82d, 0x951, 0x953, 0x954,
  0xf82, 0xf83, 0xf86, 0xf87, 0x135d, 0x135e, 0x135f, 0x17dd, 0x193a, 0x1a17, 0x1a75, 0x1a76,
  0x1a77, 0x1a78, 0x1a79, 0x1a7a, 0x1a7b, 0x1a7c, 0x1b6b, 0x1b6d, 0x1b6e, 0x1b6f, 0x1b70, 0x1b71,
  0x1b72, 0x1b73, 0x1cd0, 0x1cd1, 0x1cd2, 0x1cda, 0x1cdb, 0x1ce0, 0x1dc0, 0x1dc1, 0x1dc3, 0x1dc4,
  0x1dc5, 0x1dc6, 0x1dc7, 0x1dc8, 0x1dc9, 0x1dcb, 0x1dcc, 0x1dd1, 0x1dd2, 0x1dd3, 0x1dd4, 0x1dd5,
  0x1dd6, 0x1dd7, 0x1dd8, 0x1dd9, 0x1dda, 0x1ddb, 0x1ddc, 0x1ddd, 0x1dde, 0x1ddf, 0x1de0, 0x1de1,
  0x1de2, 0x1de3, 0x1de4, 0x1de5, 0x1de6, 0x1dfe, 0x20d0, 0x20d1, 0x20d4, 0x20d5, 0x20d6, 0x20d7,
  0x20db, 0x20dc, 0x20e1, 0x20e7, 0x20e9, 0x20f0, 0x2cef, 0x2cf0, 0x2cf1, 0x2de0, 0x2de1, 0x2de2,
  0x2de3, 0x2de4, 0x2de5, 0x2de6, 0x2de7, 0x2de8, 0x2de9, 0x2dea, 0x2deb, 0x2dec, 0x2ded, 0x2dee,
  0x2def, 0x2df0, 0x2df1, 0x2df2, 0x2df3, 0x2df4, 0x2df5, 0x2df6, 0x2df7, 0x2df8, 0x2df9, 0x2dfa,
  0x2dfb, 0x2dfc, 0x2dfd, 0x2dfe, 0x2dff, 0xa66f, 0xa67c, 0xa67d, 0xa6f0, 0xa6f1, 0xa8e0, 0xa8e1,
  0xa8e2, 0xa8e3, 0xa8e4, 0xa8e5, 0xa8e6, 0xa8e7, 0xa8e8, 0xa8e9, 0xa8ea, 0xa8eb, 0xa8ec, 0xa8ed,
  0xa8ee, 0xa8ef, 0xa8f0, 0xa8f1, 0xaab0, 0xaab2, 0xaab3, 0xaab7, 0xaab8, 0xaabe, 0xaabf, 0xaac1,
  0xfe20, 0xfe21, 0xfe22, 0xfe23, 0xfe24, 0xfe25, 0xfe26, 0x10a0f, 0x10a38, 0x1d185, 0x1d186, 0x1d187,
  0x1d188, 0x1d189, 0x1d1aa, 0x1d1ab, 0x1d1ac, 0x1d1ad, 0x1d242, 0x1d243, 0x1d244,
];
const diacriticIndex = new Map(DIACRITICS.map((code, index) => [code, index]));

const $ = (id) => document.getElementById(id);
const touch = matchMedia('(pointer: coarse)');

// ---------------------------------------------------------------------------
// Device storage: one record per origin in IndexedDB. In a secure context the
// identity seed is wrapped with a non-extractable AES-GCM key, so the seed
// itself never sits in storage in the clear.

const store = {
  open() {
    return new Promise((resolve, reject) => {
      const request = indexedDB.open('crude', 1);
      request.onupgradeneeded = () => request.result.createObjectStore('device');
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
  },
  async run(mode, fn) {
    const db = await this.open();
    try {
      return await new Promise((resolve, reject) => {
        const tx = db.transaction('device', mode);
        const result = fn(tx.objectStore('device'));
        tx.oncomplete = () => resolve(result && 'result' in result ? result.result : undefined);
        tx.onerror = () => reject(tx.error);
        tx.onabort = () => reject(tx.error);
      });
    } finally {
      db.close();
    }
  },
  async load() {
    try {
      const record = await this.run('readonly', (s) => s.get('this'));
      if (!record) return null;
      const seed = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: record.iv }, record.key, record.wrapped);
      return { seed: new Uint8Array(seed), core: record.core, device: record.device, name: record.name };
    } catch (error) {
      console.warn('crude: cannot read the saved pairing', error);
      return null;
    }
  },
  async save(device) {
    const record = { core: device.core, device: device.device, name: device.name };
    record.key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']);
    record.iv = crypto.getRandomValues(new Uint8Array(12));
    record.wrapped = await crypto.subtle.encrypt({ name: 'AES-GCM', iv: record.iv }, record.key, device.seed);
    await this.run('readwrite', (s) => s.put(record, 'this'));
  },
  async forget() {
    await this.run('readwrite', (s) => s.delete('this'));
  },
};

// ---------------------------------------------------------------------------
// Loading the two WebAssembly programs.

async function loadClient() {
  const ready = new Promise((resolve) => { globalThis.crudeClientReady = resolve; });
  const go = new globalThis.Go();
  let instance;
  try {
    ({ instance } = await WebAssembly.instantiateStreaming(fetch('crude.wasm'), go.importObject));
  } catch {
    const response = await fetch('crude.wasm');
    if (!response.ok) throw new Error(`crude.wasm: ${response.status}`);
    ({ instance } = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject));
  }
  go.run(instance).then(() => fail('The Crude client stopped. Reload the page.'));
  await ready;
  return globalThis.crudeClient;
}

// ---------------------------------------------------------------------------
// Panels: the cards for pairing, connection and errors.

const panel = {
  show({ title, text = '', identity = null, emoji = null, names = '', field = null, actions = [], tone = '' }) {
    const card = $('card');
    card.className = 'card ' + tone;
    $('card-title').textContent = title;
    $('card-text').textContent = text;
    const pin = identity?.core;
    $('card-identity').hidden = !pin;
    $('card-pin').textContent = pin ? pin.match(/.{1,4}/g).join(' ') : '';
    $('card-host-emoji').textContent = identity?.hostEmoji || '';
    $('card-pairing-label').hidden = !emoji;
    const emojiRow = $('card-emoji');
    emojiRow.replaceChildren();
    emojiRow.hidden = !emoji;
    for (const symbol of emoji || []) {
      const span = document.createElement('span');
      span.textContent = symbol;
      emojiRow.append(span);
    }
    $('card-names').textContent = names;
    $('card-names').hidden = !names;
    const input = $('card-field');
    $('card-field-label').hidden = !field;
    if (field) {
      $('card-field-label').firstChild.textContent = field.label;
      input.value = field.value;
    }
    const row = $('card-actions');
    row.replaceChildren();
    for (const action of actions) {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = action.label;
      button.className = action.primary ? 'primary' : action.danger ? 'danger' : '';
      button.addEventListener('click', () => action.run(input.value.trim()));
      row.append(button);
    }
    $('screen').inert = true;
    $('overlay').hidden = false;
    document.body.classList.add('has-card');
    const first = field && !touch.matches ? input : row.querySelector('button.primary') || row.querySelector('button');
    first?.focus({ preventScroll: true });
  },
  hide() {
    $('screen').inert = false;
    $('overlay').hidden = true;
    document.body.classList.remove('has-card');
  },
};

function status(text) {
  const bar = $('status');
  bar.textContent = text || '';
  bar.hidden = !text;
}

let toastTimer = 0;
function toast(text) {
  const box = $('toast');
  box.textContent = text;
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { box.hidden = true; }, 3500);
}

function fail(text) {
  panel.show({ title: 'Crude cannot start here', text, tone: 'bad', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
}

function defaultDeviceName() {
  const ua = navigator.userAgent;
  const device = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android'
    : /Macintosh/.test(ua) ? (navigator.maxTouchPoints > 1 ? 'iPad' : 'Mac') : /Windows/.test(ua) ? 'Windows'
      : /CrOS/.test(ua) ? 'Chromebook' : /Linux/.test(ua) ? 'Linux' : 'Browser';
  const browser = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome'
    : /Safari\//.test(ua) ? 'Safari' : '';
  return browser ? `${device} ${browser}` : device;
}

// ---------------------------------------------------------------------------
// Terminal: ghostty-web plus the parts it leaves to the page.

const themeColor = document.querySelector('meta[name="theme-color"]');

class TerminalView {
  constructor(host) {
    this.host = host;
    this.wrapper = $('screen');
    this.element = $('terminal');
    this.layer = $('images');
    this.onInput = () => {};
    this.onResize = () => {};
    this.ctrl = false;
    this.alt = false;
    this.fontSize = Number(localStorage.getItem('crude.fontSize')) || (touch.matches ? 14 : 15);
    this.term = new Terminal({
      fontSize: this.fontSize,
      fontFamily: '"Crude Mono", "JetBrains Mono", "SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", monospace',
      cursorBlink: true,
      scrollback: 5000,
      smoothScrollDuration: 0,
      theme: {
        background: '#0f141c', foreground: '#e8e6e3', cursor: '#f7a25a', cursorAccent: '#0f141c',
        selectionBackground: '#3a4458', selectionForeground: '#ffffff',
      },
    });
    // Ghostty focuses its editable host on open. Do not summon a keyboard
    // over the first tap on a phone, including after a page reload.
    this.wrapper.inert = true;
    this.term.open(this.element);
    // Android sends keyCode 229 and a beforeinput edit instead of a key.
    // Ghostty cancels that edit on its contenteditable host. Read it first.
    this.element.setAttribute('autocapitalize', 'off');
    this.element.setAttribute('autocorrect', 'off');
    this.element.spellcheck = false;
    this.element.addEventListener('beforeinput', (event) => {
      const data = softKey(event);
      if (!data) return;
      event.preventDefault();
      this.onInput(this.applyModifiers(data));
    }, true);
    this.images = new ImageLayer(this);
    this.term.onData((data) => this.onInput(this.applyModifiers(data)));
    this.term.onResize(() => this.reportSize());
    this.term.onTitleChange((title) => { document.title = title ? `${title} · Crude` : 'Crude'; });
    this.term.onRender(() => this.images.schedule());
    this.term.onScroll(() => this.images.schedule());
    this.term.attachCustomWheelEventHandler((event) => this.wheel(event));
    this.installPointer();
    this.installTouch();
    new ResizeObserver(() => this.refit()).observe(this.wrapper);
    window.visualViewport?.addEventListener('resize', () => this.followViewport());
    this.element.addEventListener('focusin', () => this.followKeyboard());
    this.element.addEventListener('focusout', () => queueMicrotask(() => this.followKeyboard()));
    this.followViewport();
  }

  // The strip above the terminal (a camera cutout, the browser's bar) takes
  // the color of Crude's header row, as a native app's status bar does.
  // One pixel is read at most four times a second, after new output.
  scheduleTint() {
    if (this.tintTimer) return;
    this.tintTimer = setTimeout(() => {
      this.tintTimer = 0;
      const canvas = this.element.querySelector('canvas');
      if (!canvas || canvas.width < 2 || canvas.height < 2) return;
      const [r, g, b] = canvas.getContext('2d').getImageData(1, 1, 1, 1).data;
      const color = `rgb(${r}, ${g}, ${b})`;
      if (color === this.tint) return;
      this.tint = color;
      document.documentElement.style.setProperty('--tint', color);
      themeColor.content = color;
    }, 250);
  }

  // The key bar shows on a touch screen only while the on-screen keyboard
  // is up: Esc, Tab and arrows help while typing. Otherwise its row goes
  // to the terminal; Crude's own dock and drawer move around.
  followKeyboard() {
    const vv = window.visualViewport;
    const focused = this.element.contains(document.activeElement);
    const up = focused && (!vv || vv.height < screen.height * 0.72);
    document.body.classList.toggle('typing', !touch.matches || up);
  }

  // Crude asks for the keyboard when the focus moves into text and puts it
  // away when the focus leaves text.
  showKeyboard(show) {
    if (!touch.matches) return;
    if (show) this.focusKeyboard();
    else if (this.element.contains(document.activeElement)) document.activeElement.blur();
  }

  mode(number) {
    return !!this.term.wasmTerm?.getMode(number, false);
  }

  get tracking() {
    return !!this.term.wasmTerm?.hasMouseTracking();
  }

  metrics() {
    const r = this.term.renderer;
    return { width: r?.charWidth || 8, height: r?.charHeight || 16 };
  }

  // The size in device pixels lets Crude send images at full resolution.
  size() {
    const m = this.metrics();
    const ratio = window.devicePixelRatio || 1;
    return {
      cols: this.term.cols, rows: this.term.rows,
      width: Math.round(this.term.cols * m.width * ratio), height: Math.round(this.term.rows * m.height * ratio),
    };
  }

  reportSize() {
    this.images.resize();
    this.onResize(this.size());
  }

  refit() {
    // Our container is independent of the canvas. Fit each resize, including
    // consecutive fullscreen and cutout updates. Ghostty overlays its scroll
    // thumb; reserving a desktop scrollbar here would waste two columns.
    const rect = this.wrapper.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const { cols, rows, top } = fitGrid(rect, this.metrics(), window.devicePixelRatio || 1, touch.matches);
    this.wrapper.style.setProperty('--grid-top', `${top}px`);
    if (cols !== this.term.cols || rows !== this.term.rows) this.term.resize(cols, rows);
    else this.images.resize();
  }

  // The on-screen keyboard shrinks the visual viewport; the terminal follows
  // it so the shell's prompt stays above the keyboard.
  followViewport() {
    const vv = window.visualViewport;
    const height = vv ? vv.height : window.innerHeight;
    document.documentElement.style.setProperty('--app-height', `${Math.round(height)}px`);
    if (vv) window.scrollTo(0, 0);
    this.followKeyboard();
  }

  write(bytes) {
    this.term.write(bytes);
    this.scheduleTint();
  }

  setFontSize(size) {
    size = Math.max(8, Math.min(32, Math.round(size)));
    if (size === this.term.options.fontSize) return;
    this.term.options.fontSize = size;
    localStorage.setItem('crude.fontSize', String(size));
    this.refit();
  }

  focusKeyboard() {
    this.term.focus();
  }

  toggleKeyboard() {
    if (this.element.contains(document.activeElement)) document.activeElement.blur();
    else this.focusKeyboard();
  }

  // Sticky Ctrl and Alt from the key bar apply to the next typed key.
  applyModifiers(data) {
    if (!this.ctrl && !this.alt) return data;
    if (this.ctrl && data.length === 1) {
      const code = data.toUpperCase().charCodeAt(0);
      if (code >= 0x40 && code <= 0x5f) data = String.fromCharCode(code & 0x1f);
      else if (data === ' ') data = '\x00';
      else if (data === '?') data = '\x7f';
    }
    if (this.alt) data = '\x1b' + data;
    this.setModifier('ctrl', false);
    this.setModifier('alt', false);
    return data;
  }

  setModifier(name, on) {
    this[name] = on;
    document.querySelector(`#keys [data-key="${name}"]`)?.setAttribute('aria-pressed', String(on));
  }

  key(name) {
    const modifier = 1 + (this.alt ? 2 : 0) + (this.ctrl ? 4 : 0);
    const arrows = { up: 'A', down: 'B', right: 'C', left: 'D', home: 'H', end: 'F' };
    let data;
    if (name in arrows) {
      const final = arrows[name];
      if (modifier > 1) data = `\x1b[1;${modifier}${final}`;
      else data = (this.mode(1) ? '\x1bO' : '\x1b[') + final;
      this.setModifier('ctrl', false);
      this.setModifier('alt', false);
      this.onInput(data);
      return;
    }
    switch (name) {
      case 'esc': data = '\x1b'; break;
      case 'tab': data = '\t'; break;
      case 'pgup': data = '\x1b[5~'; break;
      case 'pgdn': data = '\x1b[6~'; break;
      default: return;
    }
    this.onInput(this.applyModifiers(data));
  }

  // Cell coordinates on the page, 1-based. Only captured input can clamp.
  cellAt(clientX, clientY, clamp = true) {
    const rect = this.term.renderer?.getCanvas().getBoundingClientRect() || this.element.getBoundingClientRect();
    return gridPoint(clientX - rect.left, clientY - rect.top, this.metrics(), this.term, clamp);
  }

  // mouse sends one report in the encoding the shell turned on.
  mouse(button, col, row, release, mods = 0) {
    let code = button | mods;
    if (this.mode(1006)) {
      this.onInput(`\x1b[<${code};${col};${row}${release ? 'm' : 'M'}`);
      return;
    }
    if (release) code = 3 | mods;
    if (col > 223 || row > 223) return;
    // The old encoding sends raw bytes; a string would go out as UTF-8.
    this.onInput(new Uint8Array([0x1b, 0x5b, 0x4d, 32 + code, 32 + col, 32 + row]));
  }

  modsOf(event) {
    return (event.shiftKey ? 4 : 0) | (event.altKey || event.metaKey ? 8 : 0) | (event.ctrlKey ? 16 : 0);
  }

  wheel(event) {
    if (!this.tracking) return false;
    const { col, row } = this.cellAt(event.clientX, event.clientY);
    const lines = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY : event.deltaY / this.metrics().height;
    this.wheelRemainder = (this.wheelRemainder || 0) + lines;
    const steps = Math.trunc(this.wheelRemainder);
    this.wheelRemainder -= steps;
    for (let i = 0; i < Math.min(Math.abs(steps), 10); i++) this.mouse(steps < 0 ? 64 : 65, col, row, false, this.modsOf(event));
    return true;
  }

  // Desktop mouse: report presses, releases and motion while the shell
  // tracks the mouse. Shift keeps the browser's own text selection.
  installPointer() {
    const buttons = [0, 1, 2];
    let held = -1;
    let last = '';
    const capture = { capture: true };
    this.wrapper.addEventListener('mousedown', (event) => {
      if (!this.tracking || event.shiftKey) return;
      event.preventDefault();
      event.stopPropagation();
      this.term.focus();
      const { col, row } = this.cellAt(event.clientX, event.clientY);
      held = buttons[event.button] ?? 0;
      this.mouse(held, col, row, false, this.modsOf(event));
    }, capture);
    window.addEventListener('mouseup', (event) => {
      if (held < 0) return;
      const { col, row } = this.cellAt(event.clientX, event.clientY);
      this.mouse(held, col, row, true, this.modsOf(event));
      held = -1;
    }, capture);
    this.wrapper.addEventListener('mousemove', (event) => {
      if (!this.tracking || event.shiftKey) return;
      const any = this.mode(1003);
      if (!any && !(held >= 0 && this.mode(1002))) return;
      const { col, row } = this.cellAt(event.clientX, event.clientY);
      const key = `${col},${row},${held}`;
      if (key === last) return;
      last = key;
      this.mouse((held >= 0 ? held : 3) + 32, col, row, false, this.modsOf(event));
    }, capture);
    this.wrapper.addEventListener('contextmenu', (event) => {
      if (this.tracking && !event.shiftKey) event.preventDefault();
    }, capture);
  }

  // A press shows a short ripple under the finger, so even a small target
  // answers at once.
  ripple(x, y) {
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) return null;
    const rect = this.wrapper.getBoundingClientRect();
    const dot = document.createElement('span');
    dot.className = 'ripple';
    dot.style.left = `${x - rect.left}px`;
    dot.style.top = `${y - rect.top}px`;
    dot.addEventListener('animationend', () => dot.remove());
    dot.addEventListener('animationcancel', () => dot.remove());
    this.wrapper.append(dot);
    return dot;
  }

  // The first tap on a phone browser takes the whole screen: the address
  // bar and the status bar go, and the terminal gets their rows. Leaving
  // full screen is kept for the rest of the visit.
  enterFullScreen() {
    const page = document.documentElement;
    if (!touch.matches || document.fullscreenElement || !page.requestFullscreen) return;
    if (!matchMedia('(display-mode: browser)').matches || sessionStorage.getItem('crude.windowed')) return;
    page.requestFullscreen({ navigationUI: 'hide' }).then(() => {
      const left = () => {
        if (document.fullscreenElement) return;
        sessionStorage.setItem('crude.windowed', '1');
        document.removeEventListener('fullscreenchange', left);
      };
      document.addEventListener('fullscreenchange', left);
    }, () => {});
  }

  // Touch: a tap clicks where the shell tracks the mouse and opens the
  // keyboard where it does not; a vertical drag scrolls; a horizontal swipe
  // goes to Crude, which opens or closes its drawer; a long press is a right
  // click; two fingers change the text size.
  installTouch() {
    let start = null;
    let pinch = null;
    let pressTimer = 0;
    const options = { capture: true, passive: false };
    const point = (touch) => ({ x: touch.clientX, y: touch.clientY });
    const distance = (touches) => Math.hypot(touches[0].clientX - touches[1].clientX, touches[0].clientY - touches[1].clientY);
    this.wrapper.addEventListener('touchstart', (event) => {
      event.stopPropagation();
      clearTimeout(pressTimer);
      if (event.touches.length === 2) {
        start = null;
        pinch = { distance: distance(event.touches), size: this.term.options.fontSize };
        event.preventDefault();
        return;
      }
      if (event.touches.length !== 1) return;
      const p = point(event.touches[0]);
      start = { ...p, lastX: p.x, lastY: p.y, moved: false, pressed: false, remainder: 0, axis: '', dot: this.ripple(p.x, p.y) };
      pressTimer = setTimeout(() => {
        if (!start || start.moved) return;
        start.pressed = true;
        if (this.tracking) {
          const { col, row } = this.cellAt(start.x, start.y);
          this.mouse(2, col, row, false);
          this.mouse(2, col, row, true);
          navigator.vibrate?.(10);
        }
      }, 500);
    }, options);
    this.wrapper.addEventListener('touchmove', (event) => {
      event.stopPropagation();
      if (pinch && event.touches.length === 2) {
        event.preventDefault();
        this.setFontSize(pinch.size * distance(event.touches) / pinch.distance);
        return;
      }
      if (!start || event.touches.length !== 1) return;
      event.preventDefault();
      const p = point(event.touches[0]);
      if (!start.moved && Math.hypot(p.x - start.x, p.y - start.y) < 10) return;
      if (!start.moved) {
        start.axis = Math.abs(p.x - start.x) > Math.abs(p.y - start.y) ? 'x' : 'y';
        start.dot?.remove();
      }
      start.moved = true;
      clearTimeout(pressTimer);
      start.lastX = p.x;
      if (start.axis === 'x') {
        start.lastY = p.y;
        return;
      }
      const height = this.metrics().height;
      start.remainder += (start.lastY - p.y) / height;
      start.lastY = p.y;
      const steps = Math.trunc(start.remainder);
      if (steps === 0) return;
      start.remainder -= steps;
      if (this.tracking) {
        const { col, row } = this.cellAt(p.x, p.y);
        for (let i = 0; i < Math.min(Math.abs(steps), 10); i++) this.mouse(steps < 0 ? 64 : 65, col, row, false);
      } else {
        this.term.scrollLines(steps);
      }
    }, options);
    this.wrapper.addEventListener('touchend', (event) => {
      event.stopPropagation();
      clearTimeout(pressTimer);
      if (pinch) {
        if (event.touches.length < 2) pinch = null;
        event.preventDefault();
        return;
      }
      if (!start) return;
      const tap = !start.moved && !start.pressed;
      const { x, y, axis, lastX, lastY } = start;
      start = null;
      if (axis === 'x') {
        const dx = lastX - x;
        if (Math.abs(dx) >= 56 && Math.abs(dx) > 1.5 * Math.abs(lastY - y)) {
          navigator.vibrate?.(6);
          this.host.viewerEvent('gesture', dx > 0 ? 'swipe-right' : 'swipe-left');
        }
      }
      if (!tap) {
        event.preventDefault();
        return;
      }
      event.preventDefault();
      this.enterFullScreen();
      if (this.tracking) {
        const { col, row } = this.cellAt(x, y);
        this.mouse(0, col, row, false);
        this.mouse(0, col, row, true);
      } else {
        this.focusKeyboard();
      }
    }, options);
    this.wrapper.addEventListener('touchcancel', () => {
      clearTimeout(pressTimer);
      start?.dot?.remove();
      start = null;
      pinch = null;
    }, options);
  }
}

// ---------------------------------------------------------------------------
// Kitty images. Go decodes the protocol; this layer keeps the pictures and
// paints them over the placeholder cells after each terminal frame.

class ImageLayer {
  constructor(view) {
    this.view = view;
    this.canvas = view.layer;
    this.ctx = this.canvas.getContext('2d');
    this.images = new Map(); // id -> { bitmap, width, height }
    this.placements = new Map(); // id -> Map(placement id -> placement)
    this.pending = false;
    this.painted = false;
  }

  async add({ id, format, width, height, data }) {
    const entry = { width, height, bitmap: null };
    this.images.get(id)?.bitmap?.close();
    this.images.set(id, entry);
    try {
      const source = format === 'png'
        ? new Blob([data], { type: 'image/png' })
        : new ImageData(new Uint8ClampedArray(data.buffer, data.byteOffset, data.byteLength), width, height);
      const bitmap = await createImageBitmap(source);
      if (this.images.get(id) !== entry) {
        bitmap.close();
        return;
      }
      entry.bitmap = bitmap;
      this.schedule();
    } catch (error) {
      console.warn('crude: an image could not be decoded', error);
    }
  }

  place(p) {
    let byPlacement = this.placements.get(p.id);
    if (!byPlacement) this.placements.set(p.id, (byPlacement = new Map()));
    byPlacement.set(p.placement, p);
    this.schedule();
  }

  remove({ id, keepImage }) {
    const drop = (key) => {
      this.placements.delete(key);
      if (!keepImage) {
        this.images.get(key)?.bitmap?.close();
        this.images.delete(key);
      }
    };
    if (id === 0) [...new Set([...this.images.keys(), ...this.placements.keys()])].forEach(drop);
    else drop(id);
    this.schedule();
  }

  clear() {
    this.remove({ id: 0, keepImage: false });
  }

  resize() {
    const canvas = this.view.term.renderer?.getCanvas();
    if (!canvas) return;
    this.canvas.style.width = canvas.style.width;
    this.canvas.style.height = canvas.style.height;
    this.canvas.width = canvas.width;
    this.canvas.height = canvas.height;
    this.painted = true; // a resized canvas is blank; paint again
    this.schedule();
  }

  schedule() {
    if (this.pending) return;
    this.pending = true;
    requestAnimationFrame(() => {
      this.pending = false;
      this.paint();
    });
  }

  paint() {
    const term = this.view.term;
    const wasm = term.wasmTerm;
    const ctx = this.ctx;
    if (!wasm) return;
    if (this.placements.size === 0 || term.getViewportY() !== 0) {
      if (this.painted) ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
      this.painted = false;
      return;
    }
    ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
    this.painted = true;
    const ratio = window.devicePixelRatio || 1;
    const m = this.view.metrics();
    const cw = m.width * ratio;
    const ch = m.height * ratio;
    const cols = term.cols;
    const cells = wasm.getViewport();
    for (let y = 0; y < term.rows; y++) {
      let previous = null;
      for (let x = 0; x < cols; x++) {
        const cell = cells[y * cols + x];
        if (!cell || cell.codepoint !== PLACEHOLDER) {
          previous = null;
          continue;
        }
        const grapheme = wasm.getGrapheme(y, x) || [];
        let id = (cell.fg_r << 16) | (cell.fg_g << 8) | cell.fg_b;
        let row = diacriticIndex.get(grapheme[1]);
        let col = diacriticIndex.get(grapheme[2]);
        const high = diacriticIndex.get(grapheme[3]);
        if (high !== undefined) id = (id | (high << 24)) >>> 0;
        // A cell may leave out its diacritics; it then continues the cell
        // to its left (the Kitty placeholder rules).
        if (row === undefined) {
          row = previous && previous.id === id ? previous.row : 0;
        }
        if (col === undefined) {
          col = previous && previous.id === id && previous.row === row ? previous.col + 1 : 0;
        }
        previous = { id, row, col };
        this.paintCell(id, row, col, x * cw, y * ch, cw, ch, cell);
      }
    }
  }

  paintCell(id, row, col, dx, dy, cw, ch, cell) {
    const ctx = this.ctx;
    const image = this.images.get(id);
    const byPlacement = this.placements.get(id);
    const placement = byPlacement && (byPlacement.get(0) || byPlacement.values().next().value);
    ctx.fillStyle = `rgb(${cell.bg_r},${cell.bg_g},${cell.bg_b})`;
    ctx.fillRect(dx, dy, cw, ch);
    if (!image || !image.bitmap || !placement) return;
    const sx = placement.x || 0;
    const sy = placement.y || 0;
    const sw = placement.width || image.width - sx;
    const sh = placement.height || image.height - sy;
    const cols = placement.cols || Math.ceil(sw / cw);
    const rows = placement.rows || Math.ceil(sh / ch);
    if (col >= cols || row >= rows || sw <= 0 || sh <= 0) return;
    // The picture keeps its aspect ratio and sits centred in its box.
    const boxW = cols * cw;
    const boxH = rows * ch;
    const scale = Math.min(boxW / sw, boxH / sh);
    const drawW = sw * scale;
    const drawH = sh * scale;
    const originX = dx - col * cw + (boxW - drawW) / 2;
    const originY = dy - row * ch + (boxH - drawH) / 2;
    ctx.save();
    ctx.beginPath();
    ctx.rect(dx, dy, cw, ch);
    ctx.clip();
    ctx.drawImage(image.bitmap, sx, sy, sw, sh, originX, originY, drawW, drawH);
    ctx.restore();
  }
}

// ---------------------------------------------------------------------------
// Notifications. The shell sends them through the stream; a click brings
// the person back to the matching place in Crude.

const notifications = {
  shown: new Map(),
  supported: 'Notification' in window && window.isSecureContext,
  worker: null,
  onActivate: () => {},
  // A service worker shows the notifications: Chrome on Android allows no
  // other way, and a click on one reaches the page through it. The worker
  // caches nothing.
  async install(onActivate) {
    this.onActivate = onActivate;
    if (!this.supported || !('serviceWorker' in navigator)) return;
    try {
      await navigator.serviceWorker.register('sw.js', { scope: './' });
      this.worker = await navigator.serviceWorker.ready;
      navigator.serviceWorker.addEventListener('message', (event) => {
        if (event.data && event.data.type === 'activated') this.onActivate(String(event.data.key || ''));
      });
    } catch (error) {
      console.warn('crude: the notification worker did not start', error);
    }
  },
  state() {
    if (!this.supported) return 'notifications-unavailable';
    if (Notification.permission === 'granted') return 'notifications-ready';
    if (Notification.permission === 'denied') return 'notifications-denied';
    return '';
  },
  async ask() {
    if (!this.supported) return 'notifications-unavailable';
    const answer = await Notification.requestPermission();
    return answer === 'granted' ? 'notifications-ready' : answer === 'denied' ? 'notifications-denied' : '';
  },
  async show(n) {
    if (!this.supported || Notification.permission !== 'granted') return;
    if (n.quiet && document.visibilityState === 'visible' && document.hasFocus()) return;
    const options = { body: n.body, tag: n.key || undefined, silent: !!(n.silent || n.quiet), icon: 'icon-512.png', data: { key: n.key } };
    try {
      if (this.worker) {
        await this.worker.showNotification(n.title, options);
        return;
      }
      const note = new Notification(n.title, options);
      note.onclick = () => {
        window.focus();
        note.close();
        this.onActivate(n.key);
      };
      if (n.key) this.shown.set(n.key, note);
    } catch (error) {
      console.warn('crude: notification failed', error);
    }
  },
  async withdraw(key) {
    this.shown.get(key)?.close();
    this.shown.delete(key);
    if (this.worker && key) {
      for (const note of await this.worker.getNotifications({ tag: key })) note.close();
    }
  },
};

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast('Copied');
    return;
  } catch {
    // Fall back to a hidden field; this works during a key press or tap.
  }
  const field = document.createElement('textarea');
  field.value = text;
  field.setAttribute('readonly', '');
  field.className = 'offscreen';
  document.body.append(field);
  field.select();
  const ok = document.execCommand('copy');
  field.remove();
  toast(ok ? 'Copied' : 'The browser blocked the copy');
}

// ---------------------------------------------------------------------------
// The connection: pairing, connecting, reconnecting.

class App {
  constructor(client) {
    this.client = client;
    this.view = new TerminalView(this);
    this.handle = null;
    this.device = null;
    this.pairCore = this.readPairingLink();
    this.retry = 0;
    this.retryTimer = 0;
    this.connected = false;
    this.view.onInput = (data) => { if (this.connected) this.handle?.input(data); };
    this.view.onResize = (size) => { if (this.connected) this.handle?.resize(size); };
    this.files = new FileOffer((data) => this.view.onInput(data), toast);
    let hover = '';
    const leaveFiles = () => {
      if (hover) this.view.onInput('\x1b]72;t=m:x=-1:y=-1\x1b\\');
      hover = '';
    };
    this.view.wrapper.addEventListener('dragleave', (e) => {
      if (!this.view.wrapper.contains(e.relatedTarget)) leaveFiles();
    }, true);
    this.view.wrapper.addEventListener('dragover', (e) => {
      if (!e.dataTransfer?.types.includes('Files')) return;
      e.preventDefault();
      const point = this.view.cellAt(e.clientX, e.clientY, false);
      e.dataTransfer.dropEffect = this.connected && !this.files.active && point ? 'copy' : 'none';
      if (e.dataTransfer.dropEffect !== 'copy') return leaveFiles();
      const {col, row} = point;
      const cell = `x=${col - 1}:y=${row - 1}`;
      if (hover === cell) return;
      hover = cell;
      this.view.onInput(`\x1b]72;t=m:o=1:${cell};text/uri-list\x1b\\`);
    }, true);
    this.view.wrapper.addEventListener('drop', (e) => {
      if (!e.dataTransfer?.types.includes('Files')) return;
      e.preventDefault();
      e.stopPropagation();
      leaveFiles();
      if (!this.connected || !e.isTrusted || !e.dataTransfer) return;
      if (Array.from(e.dataTransfer.items).some((i) => i.webkitGetAsEntry?.()?.isDirectory)) {
        toast('Drop files, not folders.');
        return;
      }
      const point = this.view.cellAt(e.clientX, e.clientY, false);
      if (point) this.files.offer(Array.from(e.dataTransfer.files), point.col - 1, point.row - 1);
    }, true);
    this.installKeys();
    this.installPage();
    notifications.install((key) => this.handle?.event('activated', key));
    // Crude lays out for the device the person uses now: a finger gets
    // touch controls, a mouse gets shortcut hints.
    this.pointer = touch.matches ? 'touch' : 'mouse';
    window.addEventListener('pointerdown', (event) => {
      const pointer = event.pointerType === 'mouse' ? 'mouse' : 'touch';
      if (pointer === this.pointer) return;
      this.pointer = pointer;
      this.viewerEvent('pointer', pointer);
    }, { capture: true, passive: true });
  }

  viewerEvent(kind, key) {
    if (this.connected) this.handle?.event(kind, key);
  }

  async start() {
    this.device = await store.load();
    // Pasting the full pairing link over a bare address in the same tab
    // changes only the fragment. The browser does not reload the page.
    window.addEventListener('hashchange', () => {
      if (!location.hash) return;
      const pin = this.readPairingLink();
      if (this.handle) return;
      this.pairCore = pin;
      this.openAddress();
    });
    if (location.hash) this.pairCore = this.readPairingLink();
    this.openAddress();
  }

  // Strip the identity before adding the browser Back entry. A broken
  // pairing link is not a request for manual pairing at a plain address.
  readPairingLink() {
    const hash = location.hash;
    if (!hash) return '';
    history.replaceState(history.state, '', location.pathname + location.search);
    return pairingFingerprint(hash) || null;
  }

  openAddress() {
    if (this.pairCore === null) {
      this.stop();
      panel.show({
        title: 'The pairing link is incomplete',
        text: 'On the computer, open Settings → Remote access → Pair a device. Scan the QR code or copy the full link again.',
      });
      return;
    }
    if (this.device && this.pairCore && this.pairCore !== this.device.core) {
      this.stop();
      this.askRepair();
      return;
    }
    if (this.device) this.connect();
    else this.askPair();
  }

  askPair(reason = '') {
    this.stop();
    const pinned = !!this.pairCore;
    panel.show({
      title: pinned ? 'Pair this browser with Crude' : 'This browser is not paired',
      identity: pinned ? this.client.hostIdentity(this.pairCore) : null,
      text: (reason ? reason + ' ' : '') + (pinned
        ? 'Check the host identity before you pair.'
        : 'On the computer, open Settings → Remote access → Pair a device. Scan the QR code or open the full link here. To pair manually, compare the code on both screens.'),
      field: { label: 'Name for this device', value: this.pendingName || this.device?.name || defaultDeviceName() },
      actions: [{ label: pinned ? 'Pair' : 'Pair manually', primary: true, run: (name) => this.pair(name || defaultDeviceName()) }],
    });
  }

  askRepair() {
    panel.show({
      title: 'Pair with another computer?',
      identity: this.client.hostIdentity(this.pairCore),
      text: 'This browser is paired with a different computer that runs Crude. Pairing again replaces that pairing.',
      actions: [
        { label: 'Pair again', primary: true, run: () => this.askPair() },
        { label: 'Keep current', run: () => { this.pairCore = ''; this.connect(); } },
      ],
    });
  }

  pair(name) {
    // The core accepts names of up to 64 bytes of UTF-8.
    const bytes = new TextEncoder();
    while (bytes.encode(name).length > 64) name = Array.from(name).slice(0, -1).join('');
    this.pendingName = name;
    panel.show({ title: 'Connecting…', text: 'Starting a secure pairing with the computer that runs Crude.' });
    this.open({ pair: true, core: this.pairCore, name });
  }

  connect() {
    if (!this.device) {
      this.askPair();
      return;
    }
    if (!this.connectedOnce) panel.show({ title: 'Connecting…', text: 'Opening an end-to-end encrypted link to Crude.' });
    else status('Reconnecting…');
    this.open({ seed: this.device.seed, core: this.device.core });
  }

  open(options) {
    this.stop();
    this.pairing = !!options.pair;
    const size = this.view.size();
    const url = socketURL('terminal', location.href);
    // Dispatch after connect returns, even if the browser refuses the
    // socket synchronously. A stale event cannot reach a newer handle.
    const handle = this.client.connect({ ...options, ...size, url,
      on: (type, data) => queueMicrotask(() => this.event(handle, type, data)),
    });
    this.handle = handle;
  }

  stop() {
    this.files.clear();
    clearTimeout(this.retryTimer);
    this.retryTimer = 0;
    this.connected = false;
    const handle = this.handle;
    this.handle = null;
    handle?.close();
  }

  event(handle, type, data) {
    if (handle !== this.handle) return;
    switch (type) {
      case 'pairing':
        panel.show({
          title: 'Do both screens match?',
          text: 'Check the host identity and match all seven emoji in the pairing code.',
          identity: data,
          emoji: data.symbols,
          names: data.names.join(', '),
          actions: [
            { label: 'They match', primary: true, run: () => { handle.answer(true); panel.show({ title: 'Waiting for the computer…', text: 'Confirm the same emoji on the computer that runs Crude.' }); } },
            { label: 'They do not match', danger: true, run: () => handle.answer(false) },
          ],
        });
        break;
      case 'paired':
        this.device = { seed: data.seed, core: data.core, device: data.device, name: this.pendingName || defaultDeviceName() };
        this.pairCore = '';
        store.save(this.device).catch((error) => toast('The pairing could not be saved: ' + error.message));
        break;
      case 'connected':
        this.pairing = false;
        this.connected = true;
        this.connectedOnce = true;
        this.retry = 0;
        panel.hide();
        status('');
        this.view.images.clear();
        this.view.term.reset();
        this.view.refit();
        handle.resize(this.view.size());
        handle.event('pointer', this.pointer);
        if (notifications.state()) handle.event(notifications.state(), '');
        $('notify-button').hidden = !notifications.supported || Notification.permission !== 'default';
        if (!touch.matches) this.view.focusKeyboard();
        break;
      case 'output':
        this.view.write(data);
        break;
      case 'drop':
        this.files.request(data);
        break;
      case 'image':
        this.view.images.add(data);
        break;
      case 'place':
        this.view.images.place(data);
        break;
      case 'delete':
        this.view.images.remove(data);
        break;
      case 'clipboard':
        copyText(data);
        break;
      case 'keyboard':
        this.view.showKeyboard(data);
        break;
      case 'notify':
        notifications.show(data);
        break;
      case 'withdraw':
        notifications.withdraw(data);
        break;
      case 'closed':
        this.closed(handle, data);
        break;
    }
  }

  closed(handle, end) {
    this.files.clear();
    handle.close();
    this.handle = null;
    this.connected = false;
    status('');
    const again = { label: 'Open Crude again', primary: true, run: () => this.connect() };
    switch (end.reason) {
      case 'exited':
        panel.show({ title: 'Crude closed', text: end.message || 'The shell on the computer ended.', actions: [again] });
        break;
      case 'replaced':
        panel.show({ title: 'Open in another tab', text: end.message || 'Crude is open in another tab on this device.', actions: [{ label: 'Use it here', primary: true, run: () => this.connect() }] });
        break;
      case 'revoked':
      case 'failed':
        panel.show({ title: end.reason === 'failed' ? 'Crude stopped' : 'Disconnected', text: end.message, tone: 'bad', actions: [again] });
        break;
      case 'version':
        panel.show({ title: 'Crude was updated', text: end.message || 'Reload the page to get the new version.', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
        break;
      case 'refused':
        if (end.code === 'unknown_device') {
          store.forget();
          this.device = null;
          this.askPair('This browser is no longer paired.');
        } else if (end.code === 'version') {
          panel.show({ title: 'Crude was updated', text: 'Reload the page to get the new version.', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
        } else if (end.code === 'pairing_closed') {
          this.askPair(this.pairCore
            ? 'On the computer, open Settings → Remote access → Pair a device. Then try again.'
            : 'Pairing is closed.');
        } else if (end.code === 'pairing_refused') {
          this.askPair('The computer did not approve this browser.');
        } else if (this.pairing) {
          this.askPair('The computer cannot accept this request now. Wait a minute and try again.');
        } else {
          this.scheduleRetry(end.message);
        }
        break;
      case 'mismatch':
        this.askPair('Pairing was cancelled because the emoji did not match.');
        break;
      case 'identity':
        panel.show({
          title: 'The computer’s identity changed',
          text: 'Someone may be intercepting the connection. Pair again only if you reset Crude’s remote access identity on that computer yourself.',
          tone: 'bad',
          actions: [{ label: 'Forget and pair again', danger: true, run: async () => { await store.forget(); this.device = null; this.askPair(); } }],
        });
        break;
      case 'closed':
        break;
      default:
        if (this.device && !this.pairing) this.scheduleRetry(end.message);
        else this.askPair('The connection failed.');
    }
  }

  // A lost connection retries with growing pauses; going back online or
  // returning to the page retries at once.
  scheduleRetry(message) {
    clearTimeout(this.retryTimer);
    const delay = Math.min(30000, 1000 * 2 ** Math.min(this.retry, 5));
    this.retry++;
    if (this.connectedOnce) {
      status('Connection lost. Reconnecting…');
      panel.hide();
    } else {
      panel.show({ title: 'Cannot reach Crude', text: message || 'The computer that runs Crude did not answer.', tone: 'bad', actions: [{ label: 'Try now', primary: true, run: () => this.connect() }] });
    }
    this.retryTimer = setTimeout(() => this.connect(), delay);
  }

  retryNow() {
    if (this.handle || !this.device || !this.retryTimer) return;
    clearTimeout(this.retryTimer);
    this.retryTimer = 0;
    this.connect();
  }

  installKeys() {
    const bar = $('keys');
    bar.addEventListener('pointerdown', (event) => event.preventDefault()); // keep the keyboard open
    bar.addEventListener('click', (event) => {
      const button = event.target.closest('button');
      if (!button) return;
      const key = button.dataset.key;
      if (key === 'more') {
        $('more-keys').hidden = !$('more-keys').hidden;
        button.setAttribute('aria-expanded', String(!$('more-keys').hidden));
      } else if (key === 'ctrl' || key === 'alt') this.view.setModifier(key, !this.view[key]);
      else if (key === 'keyboard') this.view.toggleKeyboard();
      else if (key === 'paste') this.paste();
      else this.view.key(key);
    });
    $('notify-button').addEventListener('click', async () => {
      const state = await notifications.ask();
      $('notify-button').hidden = state !== '';
      if (state) this.handle?.event(state, '');
    });
  }

  async paste() {
    const handle = this.handle;
    try {
      const text = await navigator.clipboard.readText();
      if (text && this.connected && this.handle === handle) this.view.term.paste(text);
    } catch {
      toast('The browser blocked reading the clipboard. Long-press in the terminal and choose Paste.');
    }
  }

  installPage() {
    // Back goes to Crude as Esc instead of leaving the page.
    if (!history.state?.crude) history.pushState({ crude: true }, '');
    window.addEventListener('popstate', () => {
      if (!this.connected) return;
      if (!$('more-keys').hidden) $('keys').querySelector('[data-key="more"]').click();
      else this.view.onInput('\x1b');
      history.pushState({ crude: true }, '');
    });
    const focus = (on) => {
      if (this.connected && this.view.term.wasmTerm?.hasFocusEvents()) this.handle?.input(on ? '\x1b[I' : '\x1b[O');
    };
    window.addEventListener('focus', () => focus(true));
    window.addEventListener('blur', () => focus(false));
    window.addEventListener('online', () => this.retryNow());
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') this.retryNow();
    });
    // A page kept in the back-forward cache comes back without its link.
    window.addEventListener('pagehide', () => this.stop());
    window.addEventListener('pageshow', (event) => {
      if (event.persisted && this.device && !this.handle) this.connect();
    });
  }
}

// loadFont waits for the terminal font, so the first frame measures its
// cells with it. A font that does not load leaves the system monospace font.
async function loadFont() {
  try {
    await Promise.all(['400', '700'].map((weight) => document.fonts.load(`${weight} 16px "Crude Mono"`)));
  } catch (error) {
    console.warn('Crude Mono did not load', error);
  }
}

async function main() {
  try {
    if (!window.isSecureContext || !globalThis.crypto?.subtle) {
      fail('This browser needs HTTPS. On the computer, open Settings → Remote access → HTTPS. Then open the new pairing link.');
      return;
    }
    const [client] = await Promise.all([loadClient(), init(), loadFont()]);
    const app = new App(client);
    await app.start();
  } catch (error) {
    console.error(error);
    fail(String(error && error.message || error));
  }
}

main();
