// Crude's browser client. The Go WebAssembly client (crude.wasm) holds the
// device identity, the end-to-end link and the terminal stream; this module
// draws the terminal with ghostty-web and connects it to the browser: touch,
// mouse, keyboard helpers, Kitty images, notifications, the clipboard and the
// pairing screens.

import { BackSteps, FileOffer, Finger, fitGrid, gridPoint, inArea, Picks, SoftKeyboard, softKey } from './input.js';
import { CanvasRenderer, init, Terminal } from './ghostty-web.js';
import { DeviceShell } from './device.js';
import { pairingFingerprint, socketURL } from './pairing.js';
import { SmoothScroll } from './scroll.js';
import { Plane } from './plane.js';
import { ScrollBars } from './bars.js';
import { paintPictures, PLACEHOLDER } from './pictures.js';
import { PageSound } from './audio.js';

// Crude's large icon marks (tui/ui LargeIconMark): the glyph in the cell
// before a mark is drawn large over both cells; a pill mark also draws a
// pill of that glyph cell's background behind it.
const LARGE_ICON = 0x10f010;
const LARGE_ICON_PILL = 0x10f011;
const LARGE_ICON_LOW = 0x10f012; // centred half a row lower, beside two lines
const LARGE_ICON_HERO = 0x10f013; // an empty state's picture, about three rows tall
const LARGE_ICON_TEXT = 0x10f014; // as tall as the text of its row, beside the names of a tab strip
const LARGE_ICON_START = 0x10f015; // its ink starts at its first cell: on the page's left margin
const LARGE_ICON_END = 0x10f016; // its ink ends at its last cell: on the page's right margin
const LARGE_ICON_BAR = 0x10f017; // a destination of the tab bar, as large as the active one in its pill
const SWITCH_OFF = 0x10f018; // in the color of the track; the next cell has the color of the knob
const SWITCH_ON = 0x10f019;
const SWITCH_BUSY = 0x10f01a;
const LARGE_ICON_END_LOW = 0x10f01c; // LARGE_ICON_END beside two lines
const SWITCH_COLS = 5;
// A badge after a large icon's mark (tui/ui PaintIconBadge): the mark alone
// is a dot, the mark plus n carries the count n and BADGE_MAX shows "99+".
const LARGE_ICON_BADGE = 0x10f020;
const LEAD = 0x10f100; // moves the text after it a quarter of a row (ghostty-web leadOf)
const LEAD_LAST = 0x10f3ff;
const ICON_SCALE = 1.43; // of the text size
const TEXT_ICON_SCALE = 1;
const THROW = 220; // ms at the finger's speed: how far a sideways flick carries
const COAST = 476; // the same for a page or picture, as far as a list glides
const GRIP = 22; // CSS pixels: a handle of the selected text
const HERO_SCALE = 3.1;
const BADGE_MAX = 100;

// Kitty Unicode placeholder cells: U+10EEEE followed by row, column and
// high-byte diacritics from this table (rowcolumn-diacritics.txt). A Go test
// checks it against the table Crude's renderer uses.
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
    lastScreen.invalidate();
    await this.run('readwrite', (s) => { s.delete('this'); s.delete('screen'); });
  },
};

// lastScreen keeps a picture of the screen on this device, and shows it while
// Crude opens: a phone app comes back where it was at once. The picture takes
// no input and goes with the first frame of the shell.
const lastScreen = {
  MAX_AGE: 7 * 24 * 3600 * 1000,
  strips: ['--strip-top', '--strip-bottom'],
  generation: 0,
  // An old PNG can finish encoding after Quit or Forget.
  invalidate() {
    this.changed = false;
    this.generation++;
  },
  quit() {
    this.invalidate();
    store.run('readwrite', s => s.delete('screen'))
      .catch(error => console.warn('crude: could not remove the last screen', error));
  },
  // keep takes the picture when it changed since the last one.
  async keep(view) {
    if (!this.changed || !touch.matches || this.busy || view.scroller.active || view.plane.active) return;
    // Crude lives on the alternate screen. The primary grid is visible
    // between startup and the first frame, and again while the shell exits.
    if (!view.term.wasmTerm.isAlternateScreen()) return;
    const generation = this.generation;
    this.changed = false;
    this.busy = true;
    try {
      const source = view.term.renderer.getCanvas();
      const canvas = document.createElement('canvas');
      canvas.width = source.width;
      canvas.height = source.height;
      const ctx = canvas.getContext('2d', { alpha: false });
      ctx.drawImage(source, 0, 0);
      ctx.drawImage(view.images.canvas, 0, 0);
      view.scroller.snapshot(ctx);
      const { width, height } = source.getBoundingClientRect();
      const style = $('app').style;
      const strips = this.strips.map((name) => style.getPropertyValue(name));
      const frame = { width, height, top: view.gridTop || 0, strips, color: themeColor.content, at: Date.now() };
      // Private WebKit can store bytes in IndexedDB but not a Blob.
      const blob = await new Promise((resolve) => canvas.toBlob(resolve, 'image/png'));
      if (!blob) return;
      const picture = new Uint8Array(await blob.arrayBuffer());
      await store.run('readwrite', s => {
        if (generation === this.generation) s.put({ ...frame, picture, type: blob.type, alternate: true }, 'screen');
      });
    } catch (error) {
      console.warn('crude: the last screen is not kept', error);
    } finally {
      this.busy = false;
    }
  },
  // show puts the picture on the screen. It is false when there is none for
  // this screen size.
  async show() {
    if (!touch.matches || location.hash) return false;
    const kept = await store.run('readonly', (s) => s.get('screen')).catch(() => null);
    const rect = $('screen').getBoundingClientRect();
    if (kept?.alternate !== true || !(kept.picture instanceof Uint8Array) || kept.type !== 'image/png' ||
        ![kept.at, kept.width, kept.height, kept.top].every(Number.isFinite) ||
        !Array.isArray(kept.strips) || !this.strips.every((_, i) => typeof kept.strips[i] === 'string') ||
        Date.now() - kept.at > this.MAX_AGE || Math.abs(kept.width - rect.width) > 24 || kept.height > rect.height + 24) return false;
    const image = $('last-screen');
    image.src = URL.createObjectURL(new Blob([kept.picture], { type: kept.type }));
    try {
      await image.decode();
    } catch {
      URL.revokeObjectURL(image.src);
      image.removeAttribute('src');
      return false;
    }
    Object.assign(image.style, { width: `${kept.width}px`, height: `${kept.height}px`, top: `${kept.top}px` });
    this.strips.forEach((name, i) => $('app').style.setProperty(name, kept.strips[i]));
    themeColor.content = kept.color;
    image.hidden = false;
    panel.hide();
    return true;
  },
  get shown() { return !$('last-screen').hidden; },
  hide() {
    const image = $('last-screen');
    if (image.hidden) return;
    image.hidden = true;
    URL.revokeObjectURL(image.src);
    image.removeAttribute('src');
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
  // tone is bad for a problem, wait while the other device must answer and
  // good for a result. code is the pictures to compare. name and identity are
  // in Details, closed: they are for a person who wants to check more. runOn
  // adds the choice of where Crude runs. progress is a part of 1.
  show({ title, text = '', code = null, name = '', identity = null, actions = [], tone = '', secure = false, runOn = false, progress = null }) {
    lastScreen.hide();
    const card = $('card');
    card.className = 'card ' + tone;
    $('card-title').textContent = title;
    $('card-text').textContent = text;
    $('card-text').hidden = !text;
    const pictures = $('card-code');
    pictures.replaceChildren();
    pictures.hidden = !code;
    pictures.setAttribute('aria-label', code ? code.names.join(', ') : '');
    code?.symbols.forEach((symbol, i) => {
      const tile = document.createElement('figure');
      const picture = document.createElement('span');
      const caption = document.createElement('figcaption');
      picture.textContent = symbol;
      caption.textContent = code.names[i];
      tile.append(picture, caption);
      pictures.append(tile);
    });
    const pin = identity?.core;
    $('card-details').hidden = !pin && !name && !runOn;
    $('card-run-on-label').hidden = !runOn;
    $('card-run-on').value = localStorage.getItem('crude.runOn') || 'auto';
    $('card-progress').hidden = progress === null;
    if (progress !== null) fill($('card-progress'), progress);
    $('card-details').open = false;
    $('card-identity').hidden = !pin;
    $('card-pin').textContent = pin ? pin.match(/.{1,4}/g).join(' ') : '';
    $('card-host-emoji').textContent = identity?.hostEmoji || '';
    const input = $('card-field');
    $('card-field-label').hidden = !name;
    input.value = name;
    $('card-private').hidden = !secure;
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
    // A finger needs no mark on the button that Enter would press.
    (touch.matches ? card : row.querySelector('button.primary') || row.querySelector('button') || card).focus({ preventScroll: true });
  },
  hide() {
    $('screen').inert = false;
    $('overlay').hidden = true;
    $('card-text').replaceChildren();
    document.body.classList.remove('has-card');
  },
};

// fill shows a part of 1 in a progress bar.
function fill(bar, part) {
  bar.setAttribute('aria-valuenow', String(Math.round(part * 100)));
  bar.firstElementChild.style.transform = `scaleX(${part})`;
}

function status(text) {
  const bar = $('status');
  bar.textContent = text || '';
  bar.hidden = !text;
}

let toastTimer = 0;
function toast(text, action = null) {
  const box = $('toast');
  const hide = () => { box.hidden = true; box.replaceChildren(); };
  box.textContent = text;
  if (action) {
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = action.label;
    button.onclick = () => { hide(); action.run(); };
    box.append(button);
  }
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(hide, action ? 12000 : 3500);
}

function fail(text) {
  panel.show({ title: 'Crude cannot start here', text, tone: 'bad', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
}

// thisDevice is the word that a person has for the device in the hand.
function thisDevice() {
  const ua = navigator.userAgent;
  if (/iPad/.test(ua) || /Macintosh/.test(ua) && navigator.maxTouchPoints > 1 || /Android/.test(ua) && !/Mobile/.test(ua)) return 'tablet';
  return /iPhone|Android/.test(ua) ? 'phone' : 'browser';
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

// luminance is how light the background of a cell looks, from 0 to 1.
const luminance = (cell) => (0.299 * cell.bg_r + 0.587 * cell.bg_g + 0.114 * cell.bg_b) / 255;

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
    this.keyboard = new SoftKeyboard();
    this.touchState = {}; // what fingers can do now (showTouch)
    this.grips = [0, 1].map(() => {
      const grip = document.createElement('div');
      grip.className = 'grip';
      grip.hidden = true;
      return grip;
    });
    this.wrapper.append(...this.grips);
    this.fontSize = Number(localStorage.getItem('crude.fontSize')) || (touch.matches ? 14 : 15);
    this.term = new Terminal({
      fontSize: this.fontSize,
      // Reading text on a phone needs air: 2 pixels at the usual size.
      lineGap: touch.matches ? 1 / 7 : 0,
      fontFamily: '"Crude Mono", "JetBrains Mono", "SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", monospace',
      cursorBlink: true,
      scrollback: 5000,
      smoothScrollDuration: 0,
      theme: {
        background: '#1a1a1c', foreground: '#dfe1e5', cursor: '#f7a25a', cursorAccent: '#1a1a1c',
        selectionBackground: '#43454a', selectionForeground: '#ffffff',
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
    this.chooseField();
    touch.addEventListener('change', () => this.chooseField());
    // The hidden field only passes keys on. Text that a word suggestion left in
    // it must not become a part of the next word.
    this.term.textarea.addEventListener('compositionend', () => setTimeout(() => { this.term.textarea.value = ''; }));
    this.term.textarea.addEventListener('input', (event) => { if (!event.isComposing) this.term.textarea.value = ''; });
    this.element.addEventListener('beforeinput', (event) => {
      const data = softKey(event);
      if (!data) return;
      event.preventDefault();
      this.onInput(this.applyModifiers(data));
    }, true);
    this.images = new ImageLayer(this);
    this.scroller = new SmoothScroll(this, (rows, cell) => this.scrollRows(rows, cell), diacriticIndex);
    this.plane = new Plane(this);
    this.bars = new ScrollBars(this);
    this.term.onData((data) => this.onInput(this.applyModifiers(data)));
    this.term.onResize(() => this.reportSize());
    this.term.onTitleChange((title) => { document.title = title ? `${title} · Crude` : 'Crude'; });
    this.term.onRender(() => this.followFrame());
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

  // The strips around the terminal (a camera cutout, the gesture bar, a
  // fraction of a cell) continue Crude's first and last row, as a native
  // app's bars run under the system bars. A row can start with another
  // surface, such as the navigation rail or an open drawer: its strip changes
  // color at the same place. The colors come from the terminal's cells: a read
  // of the canvas would make the browser draw it without the GPU.
  tint(cells) {
    const { cols, rows } = this.term;
    const box = this.term.renderer?.getCanvas().getBoundingClientRect();
    if (!box?.width || cells.length < cols * rows) return;
    const edge = (row) => {
      const color = (col) => {
        const cell = cells[row * cols + col];
        return `rgb(${cell.bg_r}, ${cell.bg_g}, ${cell.bg_b})`;
      };
      const left = color(0);
      const right = color(cols - 1);
      let split = 0;
      while (left !== right && color(split) !== right) split++;
      return { right, light: luminance(cells[row * cols + cols - 1]) > 0.5, strip: `linear-gradient(to right, ${left} ${(box.left + split * box.width / cols).toFixed(2)}px, ${right} 0)` };
    };
    // The margins beside the grid, which large text makes wider, continue the
    // first and last column in the same way.
    const side = (col) => {
      const stops = [];
      let last = '';
      for (let row = 0; row < rows; row++) {
        const cell = cells[row * cols + col];
        const color = `rgb(${cell.bg_r}, ${cell.bg_g}, ${cell.bg_b})`;
        if (color === last) continue;
        const at = `${(box.top + row * box.height / rows).toFixed(2)}px`;
        if (last) stops.push(`${last} ${at}`, `${color} ${at}`);
        else stops.push(`${color} 0`);
        last = color;
      }
      stops.push(`${last} 100%`);
      return `linear-gradient(to bottom, ${stops.join(', ')})`;
    };
    const top = edge(0);
    const bottom = edge(rows - 1);
    const left = side(0), right = side(cols - 1);
    const key = [top.strip, bottom.strip, left, right, box.left, box.right].join();
    if (key === this.tints) return;
    this.tints = key;
    const style = $('app').style;
    style.setProperty('--strip-top', top.strip);
    style.setProperty('--strip-bottom', bottom.strip);
    style.setProperty('--strip-left', left);
    style.setProperty('--strip-right', right);
    style.setProperty('--strip-left-width', `${Math.max(0, box.left)}px`);
    style.setProperty('--strip-right-width', `${Math.max(0, innerWidth - box.right)}px`);
    style.setProperty('--bar', bottom.right);
    style.setProperty('--bar-ink', bottom.light ? '#1a1a1c' : '#dfe1e5');
    if (themeColor.content !== top.right) themeColor.content = top.right;
  }

  // followFrame draws what the page adds to a terminal frame, in that same
  // frame: a frame later, icons and strips would trail behind the text while
  // a drawer or a list moves. A mouse page has no icons or strips; only its
  // window color follows, and that can wait.
  followFrame() {
    if (touch.matches) {
      const frame = this.term.renderer.frame;
      const cells = frame?.buffer === this.term.wasmTerm ? frame.cells : this.term.wasmTerm.getViewport();
      this.images.paint(cells);
      this.scroller.follow(cells);
      this.tint(cells);
      return;
    }
    this.images.paint();
    this.tintTimer ||= setTimeout(() => {
      this.tintTimer = 0;
      if (this.term.wasmTerm) this.tint(this.term.wasmTerm.getViewport());
    }, 250);
  }

  // The key bar (Esc, Tab, Ctrl, arrows) shows on a touch screen only while
  // the on-screen keyboard is up for code or a terminal. Prose needs no
  // extra keys, so a message keeps the whole height. Crude hears when the
  // keyboard comes and goes, also when the person closes it, so its own
  // chrome can give way to the keyboard.
  followKeyboard() {
    const vv = window.visualViewport;
    const focused = this.element.contains(document.activeElement);
    const change = touch.matches && this.keyboard.follow(focused, vv ? vv.height : 0, screen.height);
    document.body.classList.toggle('typing', !touch.matches || (this.keyboard.up && this.keyMode === 2));
    if (change) {
      if (change.release) document.activeElement.blur();
      this.host.viewerEvent('keyboard', change.state);
    }
  }

  // Crude asks for the keyboard when the person taps into text (mode 1 for
  // prose, 2 for code or a terminal, 3 for a number) and puts it away (0)
  // when the focus leaves text. The page never opens the keyboard by itself.
  showKeyboard(mode) {
    if (!touch.matches) return;
    this.keyMode = mode;
    if (mode) this.field.inputMode = mode === 3 ? 'decimal' : 'text';
    if (mode) this.focusKeyboard();
    else if (this.element.contains(document.activeElement)) document.activeElement.blur();
    this.followKeyboard();
  }

  mode(number) {
    return !!this.term.wasmTerm?.getMode(number, false);
  }

  get tracking() {
    return !!this.term.wasmTerm?.hasMouseTracking();
  }

  metrics() {
    const r = this.term.renderer;
    // shift is how far the middle of the capitals is below the row's middle.
    return { width: r?.charWidth || 8, height: r?.charHeight || 16, shift: r?.metrics?.pillShift || 0 };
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
    this.plane.reset();
    this.scroller.resize();
    this.bars.resize();
    this.images.resize();
    this.onResize(this.size());
  }

  refit() {
    // Our container is independent of the canvas. Fit each resize, including
    // consecutive fullscreen and cutout updates. Ghostty overlays its scroll
    // thumb; reserving a desktop scrollbar here would waste two columns.
    const rect = this.wrapper.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const { cols, rows, top } = fitGrid(rect, this.metrics(), window.devicePixelRatio || 1, touch.matches, this.keyboard.up ? this.gridTop : undefined);
    if (!this.keyboard.up) this.gridTop = top;
    this.wrapper.style.setProperty('--grid-top', `${top}px`);
    if (cols !== this.term.cols || rows !== this.term.rows) this.term.resize(cols, rows);
    else this.images.resize();
    this.placeGrips();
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
  }

  setFontSize(size) {
    size = Math.max(touch.matches ? 10 : 8, Math.min(32, Math.round(size)));
    if (size === this.term.options.fontSize) return;
    this.term.options.fontSize = size;
    localStorage.setItem('crude.fontSize', String(size));
    this.refit();
  }

  // Ghostty makes the whole terminal one editable element. A phone's browser
  // then treats it as a text box: it draws its own selection handles over
  // Crude, opens the keyboard on a long press and scrolls the page to show the
  // box. So a finger never gets an editable terminal, and a small hidden field
  // takes the keyboard.
  chooseField() {
    if (touch.matches) this.element.removeAttribute('contenteditable');
    else this.element.setAttribute('contenteditable', 'true');
    this.element.tabIndex = touch.matches ? -1 : 0;
  }

  get field() { return touch.matches ? this.term.textarea : this.element; }

  focusKeyboard() {
    if (touch.matches) this.field.focus({ preventScroll: true });
    else this.term.focus();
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
    const cell = this.metrics();
    const x = clientX - rect.left, y = clientY - rect.top;
    const shift = this.scroller.offset(x / cell.width, y / cell.height);
    return gridPoint(x, y + shift * cell.height, cell, this.term, clamp);
  }

  // mouse sends one report in the encoding the shell turned on.
  // mouse reports a button, times in a row. A run goes out as one message: a
  // shell on this device draws after each message.
  mouse(button, col, row, release, mods = 0, times = 1) {
    let code = button | mods;
    if (this.mode(1006)) {
      this.onInput(`\x1b[<${code};${col};${row}${release ? 'm' : 'M'}`.repeat(times));
      return;
    }
    if (release) code = 3 | mods;
    if (col > 223 || row > 223) return;
    // The old encoding sends raw bytes; a string would go out as UTF-8.
    const report = [0x1b, 0x5b, 0x4d, 32 + code, 32 + col, 32 + row];
    this.onInput(new Uint8Array(Array(times).fill(report).flat()));
  }

  modsOf(event) {
    return (event.shiftKey ? 4 : 0) | (event.altKey || event.metaKey ? 8 : 0) | (event.ctrlKey ? 16 : 0);
  }

  wheel(event) {
    if (!this.tracking) return false;
    const { col, row } = this.cellAt(event.clientX, event.clientY);
    const lines = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY : event.deltaY / this.metrics().height;
    // Crude scrolls three rows for one wheel event of a mouse.
    this.wheelRemainder = (this.wheelRemainder || 0) + lines / 3;
    const steps = Math.trunc(this.wheelRemainder);
    this.wheelRemainder -= steps;
    if (steps) this.mouse(steps < 0 ? 64 : 65, col, row, false, this.modsOf(event), Math.min(Math.abs(steps), 10));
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
    // Crude has its own menus. A long press sends this event too, and the
    // terminal would answer it with the focus and so with the keyboard.
    this.wrapper.addEventListener('contextmenu', (event) => {
      if (!this.tracking || event.shiftKey) return;
      event.preventDefault();
      event.stopPropagation();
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

  // Paint rows ahead with the same Ghostty parser, renderer and icon layer
  // as the terminal. The offscreen buffer has no input or render loop.
  renderRows(cols, lines) {
    const { options, ghostty } = this.term;
    const rows = lines.length;
    let page = this.rowPage;
    if (!page || page.term.cols !== cols || page.term.rows !== rows || page.size !== options.fontSize) {
      page?.term.wasmTerm.free();
      page?.term.renderer.dispose();
      const { fontSize, lineGap, fontFamily, theme } = options;
      const renderer = new CanvasRenderer(document.createElement('canvas'), { fontSize, lineGap, fontFamily, theme });
      const wasmTerm = ghostty.createTerminal(cols, rows, { ...this.term.buildWasmConfig(), scrollbackLimit: 0 });
      const term = { cols, rows, options, renderer, wasmTerm, getViewportY: () => 0 };
      page = this.rowPage = { term, size: options.fontSize, layer: document.createElement('canvas'), metrics: () => this.metrics() };
      page.images = new ImageLayer(page);
      // Bitmaps have one owner. A prepared tile borrows them synchronously
      // and only the visible layer can replace them or close them.
      page.images.images = this.images.images;
      page.images.placements = this.images.placements;
    }
    const { wasmTerm, renderer } = page.term;
    wasmTerm.write('\x1b[?25l\x1b[0m\x1b[2J\x1b[H' + lines.join('\r\n'));
    renderer.render(wasmTerm, true);
    const cells = renderer.frame.cells;
    page.images.paint(cells);
    // The high byte is optional in Kitty. A low-byte match is enough to
    // know which tiles might need a new copy after image decoding.
    const pictures = new Set();
    for (const cell of cells) {
      if (cell.codepoint === PLACEHOLDER) pictures.add(cell.fg_r << 16 | cell.fg_g << 8 | cell.fg_b);
    }
    const canvas = renderer.getCanvas();
    const ctx = canvas.getContext('2d');
    ctx.save();
    ctx.resetTransform();
    ctx.drawImage(page.layer, 0, 0);
    ctx.restore();
    return { canvas, pictures };
  }

  scrollToRow({ col, row }, target) {
    this.host.viewerEvent('gesture', JSON.stringify({ name: 'scroll', x: col - 1, y: row - 1, row: target, origin: this.scroller.buffer?.frame.origin, serial: this.scroller.nextSerial(true) }));
  }

  // Scroll the surface under the cell by whole rows: one wheel event for
  // each row. The picture slides between them (scroll.js).
  scrollRows(rows, { col, row }) {
    if (!this.tracking) {
      this.term.scrollLines(rows);
      return;
    }
    if (rows) this.mouse(rows < 0 ? 64 : 65, col, row, false, 0, Math.abs(rows));
  }

  // Touch: a tap clicks; a drag up or down scrolls and a flick glides; a
  // sideways drag goes to Crude with the cell where it started, so that a tab
  // strip or the drawer follows the finger (Finger tells these apart). A page,
  // picture or scene follows one finger each way and two fingers zoom it, or
  // one finger draws on it and two move it;
  // elsewhere two fingers change the text size. A long press selects the word
  // under it, or opens the menu where there is no text. A tap never opens the
  // keyboard by itself: Crude asks for it when the tap lands in text. A drag
  // scrolls what the finger first touched, wherever it goes.
  installTouch() {
    let finger = null; // the finger on the screen
    let caught = false; // it stopped moving content, so it presses nothing
    let dot = null; // its ripple
    let pinch = null; // two fingers: the text size, or a zoom of an area
    let pressTimer = 0;
    const picks = new Picks();
    const options = { capture: true, passive: false };
    const gesture = (name, fields) => this.host.viewerEvent('gesture', JSON.stringify({ name, ...fields }));
    const onStrip = (x, y) => {
      const rect = this.term.renderer.getCanvas().getBoundingClientRect();
      const { width, height } = this.metrics();
      return this.scroller.press((x - rect.left) / width, (y - rect.top) / height);
    };
    const press = (name, { x, y, row, buffer }) => {
      if (buffer !== this.scroller.buffer) return;
      const serial = name === 'tap' ? this.scroller.nextSerial() : undefined;
      gesture(name, { x, y, row: buffer.base + row, origin: buffer.frame.origin, content: true, serial });
    };
    const spread = ([a, b]) => ({ size: Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY), x: (a.clientX + b.clientX) / 2, y: (a.clientY + b.clientY) / 2 });
    // drop ends what one finger did when another one joins it.
    const drop = () => {
      clearTimeout(pressTimer);
      if (finger?.axis === 'y') this.scroller.release(0);
      if (finger?.axis === 'x') gesture('drag-end');
      if (finger?.axis === 'pan') gesture('pan-end');
      if (finger?.axis === 'draw') gesture('draw-cancel');
      finger = null;
    };
    // draw reports points of a stroke, in cells and parts of them.
    const draw = (name, points) => {
      const rect = this.term.renderer.getCanvas().getBoundingClientRect(), { width, height } = this.metrics();
      gesture(name, { path: points.map(([x, y]) => [(x - rect.left) / width, (y - rect.top) / height]) });
    };
    const areaAt = (x, y) => {
      const cell = this.cellAt(x, y);
      return inArea(this.touchState.areas, cell.col - 1, cell.row - 1);
    };
    // pickMove tells Crude the text that a selecting finger reached.
    const pickMove = (pick, t) => {
      const cell = this.cellAt(t.clientX + pick.aim.x, t.clientY + pick.aim.y);
      if (picks.moved(pick, cell)) gesture('pick-move', { finger: pick.place, x: cell.col - 1, y: cell.row - 1 });
    };
    this.wrapper.addEventListener('touchstart', (event) => {
      event.stopPropagation();
      if (this.plane.tracking) {
        event.preventDefault();
        this.plane.rebase(event.touches, event.timeStamp);
        return;
      }
      caught = this.plane.halt() || this.scroller.halt();
      const added = event.changedTouches[0];
      const grip = this.grips.indexOf(event.target);
      if (grip >= 0) {
        event.preventDefault();
        drop();
        const tip = this.gripTip(grip);
        const pick = picks.add(added.identifier, { x: tip.x - added.clientX, y: tip.y - added.clientY });
        if (pick) gesture('pick-grab', { finger: pick.place, last: grip === 1 });
        return;
      }
      if (picks.size) { // a second finger helps the one that selects
        event.preventDefault();
        const pick = picks.add(added.identifier);
        if (pick) pickMove(pick, added);
        return;
      }
      if (event.touches.length === 2) {
        event.preventDefault();
        drop();
        dot?.remove();
        const from = spread(event.touches);
        const area = this.plane.at(from.x, from.y);
        if (area) {
          this.plane.begin(area, event.touches, event.timeStamp);
          return;
        }
        pinch = { ...from, text: this.term.options.fontSize, zooms: Boolean(areaAt(from.x, from.y)) };
        return;
      }
      if (event.touches.length !== 1) return;
      clearTimeout(pressTimer);
      const { clientX: x, clientY: y } = added;
      const surface = this.plane.at(x, y);
      // A sharp layout may still be on its way. Drag the picture actually
      // on screen until the shell has taken it back.
      const local = surface && !surface.plane.free;
      const area = local && (surface.columns || this.plane.active) ? { ...surface, columns: true, rows: true } : areaAt(x, y);
      const pressed = finger = new Finger(x, y, event.timeStamp, this.metrics(), area);
      if (local) pressed.surface = surface;
      pressed.strip = onStrip(x, y);
      pressed.fromCell = pressed.strip ? { col: pressed.strip.x + 1, row: pressed.strip.y + 1 } : this.cellAt(x, y);
      if (pressed.area?.coasting) {
        gesture('pan-stop');
        caught = true;
      }
      if (pressed.area?.draws) return;
      dot = caught ? null : this.ripple(x, y);
      pressTimer = setTimeout(() => {
        if (finger !== pressed || pressed.axis || caught) return;
        if (pressed.surface && this.plane.at(x, y)?.plane.owner !== pressed.surface.plane.owner) return;
        this.plane.forgetTap();
        pressed.held = true;
        if (!this.tracking) return;
        const cell = this.cellAt(x, y);
        picks.moved(picks.add(added.identifier), cell);
        if (pressed.strip) press('pick', pressed.strip);
        else gesture('pick', { x: cell.col - 1, y: cell.row - 1 });
        navigator.vibrate?.(10);
      }, 450);
    }, options);
    this.wrapper.addEventListener('touchmove', (event) => {
      event.stopPropagation();
      if (this.plane.tracking) {
        event.preventDefault();
        this.plane.move(event.touches, event.timeStamp);
        return;
      }
      if (picks.size) {
        event.preventDefault();
        for (const t of event.changedTouches) {
          const pick = picks.fingers.get(t.identifier);
          if (pick) pickMove(pick, t);
        }
        return;
      }
      if (pinch && event.touches.length === 2) {
        event.preventDefault();
        const now = spread(event.touches), cell = this.metrics(), scale = now.size / Math.max(1, pinch.size);
        if (!pinch.zooms) return this.setFontSize(pinch.text * scale);
        const from = this.cellAt(pinch.x, pinch.y);
        pinch.moved = true;
        return gesture('zoom', { scale, columns: (now.x - pinch.x) / cell.width, rows: (now.y - pinch.y) / cell.height, x: from.col - 1, y: from.row - 1 });
      }
      if (!finger || event.touches.length !== 1) return;
      event.preventDefault();
      const moved = finger.move(event.touches[0].clientX, event.touches[0].clientY, event.timeStamp);
      if (!moved) return;
      dot?.remove();
      this.plane.forgetTap();
      if (moved.pan && finger.surface) {
        clearTimeout(pressTimer);
        const area = this.plane.at(finger.x, finger.y);
        if (area?.plane.owner === finger.surface.plane.owner) {
          this.plane.begin(area, [{ clientX: finger.x, clientY: finger.y }], finger.at);
          this.plane.move(event.touches, event.timeStamp);
        }
        finger = null;
        return;
      }
      if (moved.draw) return draw('draw', moved.draw);
      const from = finger.fromCell;
      if ('scroll' in moved) {
        if (moved.starts) this.scroller.grab(from);
        this.scroller.drag(moved.scroll);
      }
      else gesture(moved.pan ? 'pan' : 'drag', { ...(moved.pan || moved), x: from.col - 1, y: from.row - 1 });
    }, options);
    this.wrapper.addEventListener('touchend', (event) => {
      event.stopPropagation();
      event.preventDefault();
      clearTimeout(pressTimer);
      if (this.plane.tracking) {
        const orbit = this.plane.source.free && event.touches.length === 1;
        this.plane.lift(event.touches, event.timeStamp);
        if (orbit) {
          // After a pinch the remaining finger can turn the scene. Its
          // release is not a tap or a second throw.
          const { clientX: x, clientY: y } = event.touches[0];
          finger = new Finger(x, y, event.timeStamp, this.metrics(), areaAt(x, y));
          finger.fromCell = this.cellAt(x, y);
          finger.held = finger.afterPinch = true;
        }
        return;
      }
      if (picks.size) {
        for (const t of event.changedTouches) if (picks.remove(t.identifier)) gesture('pick-end');
        if (!picks.size) finger = null;
        return;
      }
      if (pinch) {
        if (pinch.moved) gesture('zoom-end');
        pinch.moved = false;
        if (!event.touches.length) pinch = null;
        return;
      }
      if (!finger) return;
      if (finger.area?.draws) { // a tap is a dot
        draw('draw-end', finger.axis ? [] : [[finger.x, finger.y]]);
        finger = null;
        return;
      }
      const { axis, fromCell: cell } = finger;
      const { tap, vx, vy } = finger.end(event.timeStamp);
      if (axis === 'pan') {
        const speed = finger.panned(vx, vy);
        const coast = !finger.afterPinch && Math.hypot(speed.columns, speed.rows) > 0.012 ? COAST : 0;
        gesture('pan-end', finger.panned(vx * coast, vy * coast));
      } else if (axis === 'x') {
        const columns = Math.round(vx * THROW / this.metrics().width);
        if (Math.abs(vx) > 0.25) gesture(vx > 0 ? 'swipe-right' : 'swipe-left', { columns });
        else gesture('drag-end');
      } else if (tap) {
        if (axis === 'y') this.scroller.undo(); // the press is on what was under it first
        if (!caught && this.tracking) {
          const hit = finger.strip || onStrip(finger.x, finger.y);
          const click = () => {
            if (hit) return press('tap', hit);
            this.mouse(0, cell.col, cell.row, false);
            this.mouse(0, cell.col, cell.row, true);
          };
          if (!finger.surface) click();
          else {
            const surface = this.plane.at(finger.x, finger.y);
            if (surface?.plane.owner === finger.surface.plane.owner) this.plane.tap(surface, finger.x, finger.y, click);
          }
        }
      } else if (axis === 'y') {
        const velocity = -vy / this.metrics().height; // rows per ms
        this.scroller.release(Math.abs(velocity) > 0.012 ? Math.max(-0.35, Math.min(0.35, velocity)) : 0);
      }
      finger = null;
    }, options);
    this.wrapper.addEventListener('touchcancel', () => {
      this.plane.cancel();
      dot?.remove();
      drop();
      if (picks.size) gesture('pick-end');
      picks.fingers.clear();
      if (pinch?.moved) gesture('zoom-end');
      pinch = null;
    }, options);
  }

  // showTouch learns from Crude which parts of the screen follow fingers, and
  // where text is selected: a handle hangs at each end of it, as in every
  // phone app.
  showTouch(state) {
    this.touchState = state;
    this.plane.update(state.areas);
    this.scroller.touch(state);
    this.bars.update();
    this.placeGrips();
  }

  // gripTip is the middle of the row of text at the end that a handle moves.
  gripTip(index) {
    const at = index ? this.touchState.picked.last : this.touchState.picked.first;
    const rect = this.term.renderer.getCanvas().getBoundingClientRect(), { width, height } = this.metrics();
    // The last character is before its edge, the first one after it.
    const y = at.y - this.scroller.offset(at.x + (index ? -0.5 : 0.5), at.y + 0.5);
    return { x: rect.left + at.x * width + (index ? -width : width) / 2, y: rect.top + (y + 0.5) * height, edge: rect.left + at.x * width, below: rect.top + (y + 1) * height };
  }

  placeGrips() {
    const picked = this.touchState.picked;
    const wrapper = this.wrapper.getBoundingClientRect();
    this.grips.forEach((grip, index) => {
      grip.hidden = this.plane.active || this.scroller.active || !(picked && (index ? picked.last : picked.first));
      if (grip.hidden) return;
      const { edge, below } = this.gripTip(index);
      // A handle that would leave the screen hangs to the other side.
      const right = index ? edge - wrapper.left + GRIP <= wrapper.width : edge - wrapper.left < GRIP;
      grip.classList.toggle('right', right);
      grip.style.left = `${edge - wrapper.left - (right ? 0 : GRIP)}px`;
      grip.style.top = `${below - wrapper.top}px`;
    });
  }
}

// ---------------------------------------------------------------------------
// Kitty images. Go decodes the protocol; this layer keeps the pictures and
// paints them over the placeholder cells after each terminal frame.

const NO_ROWS = new Set();

const MAX_BITMAP = 16e6; // pixels that one picture keeps in memory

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
    this.view.plane.retire(this.images.get(id)?.bitmap);
    this.images.set(id, entry);
    try {
      const file = format === 'file';
      const source = file ? new Blob([data])
        : new ImageData(new Uint8ClampedArray(data.buffer, data.byteOffset, data.byteLength), width, height);
      // A large photo has several times the pixels of a phone's screen, and
      // each takes four bytes.
      const small = Math.min(1, Math.sqrt(MAX_BITMAP / (width * height)));
      const bitmap = await createImageBitmap(source, { ...(file && { imageOrientation: 'none' }),
        ...(small < 1 && { resizeWidth: Math.round(width * small), resizeHeight: Math.round(height * small), resizeQuality: 'high' }) });
      if (this.images.get(id) !== entry) {
        bitmap.close();
        return;
      }
      entry.bitmap = bitmap;
      this.view.scroller.picturesChanged(id);
      this.schedule();
      this.view.plane.decoded(id, bitmap);
    } catch (error) {
      console.warn('crude: an image could not be decoded', error);
    }
  }

  place(p) {
    let byPlacement = this.placements.get(p.id);
    if (!byPlacement) this.placements.set(p.id, (byPlacement = new Map()));
    byPlacement.set(p.placement, p);
    this.view.scroller.picturesChanged(p.id);
    this.schedule();
  }

  remove({ id, keepImage }) {
    const drop = (key) => {
      this.placements.delete(key);
      if (!keepImage) {
        this.view.plane.retire(this.images.get(key)?.bitmap);
        this.images.delete(key);
      }
    };
    if (id === 0) [...new Set([...this.images.keys(), ...this.placements.keys()])].forEach(drop);
    else drop(id);
    this.view.scroller.picturesChanged(id);
    this.schedule();
  }

  clear() {
    this.remove({ id: 0, keepImage: false });
  }

  resize() {
    this.match();
    this.painted = true; // a resized canvas is blank; paint again
    this.schedule();
  }

  // match gives the layer the terminal canvas's size. The terminal resizes
  // its canvas when it next draws, after the resize event, so every paint
  // checks again; drawing device pixels on a stale canvas misplaces them.
  match() {
    const canvas = this.view.term.renderer?.getCanvas();
    if (!canvas) return false;
    if (this.canvas.width === canvas.width && this.canvas.height === canvas.height &&
      this.canvas.style.width === canvas.style.width && this.canvas.style.height === canvas.style.height) return false;
    this.canvas.style.width = canvas.style.width;
    this.canvas.style.height = canvas.style.height;
    this.canvas.width = canvas.width;
    this.canvas.height = canvas.height;
    return true;
  }

  schedule() {
    if (this.pending) return;
    this.pending = true;
    requestAnimationFrame(() => {
      this.pending = false;
      this.paint();
    });
  }

  // paint draws the layer from the terminal's cells; it reads them when the
  // caller has not.
  paint(cells) {
    const term = this.view.term;
    const wasm = term.wasmTerm;
    const ctx = this.ctx;
    if (!wasm) return;
    if (this.match()) this.painted = false; // a resized canvas is blank
    if (!this.painted) this.pictures = null;
    // Only a touch shell writes large icons, so only a touch page scans for them.
    const icons = touch.matches;
    if ((this.placements.size === 0 && !icons) || term.getViewportY() !== 0) {
      if (this.painted) ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
      this.painted = false;
      return;
    }
    this.painted = true;
    const ratio = window.devicePixelRatio || 1;
    const m = this.view.metrics();
    const cw = m.width * ratio;
    const ch = m.height * ratio;
    const cols = term.cols;
    // An image may decode without a terminal change. Reuse its coordinates,
    // but resolve against the latest placement and bitmap on every paint.
    const frame = term.renderer.frame;
    const current = frame?.buffer === wasm;
    cells ??= current ? frame.cells : wasm.getViewport();
    const dirty = current ? (this.frame === frame ? NO_ROWS : frame.rows) : undefined;
    paintPictures(this, cells, cw, ch, diacriticIndex, dirty);
    this.frame = frame;
    if (!icons) return;
    for (let y = 0; y < term.rows; y++) {
      let lead = null; // the text beside a small icon stands between two rows
      for (let x = 0; x < cols; x++) {
        const cell = cells[y * cols + x];
        if (cell && cell.codepoint >= LEAD && cell.codepoint <= LEAD_LAST) lead = term.renderer.leadOf(cell, x);
        if (x > 0 && cell && (cell.codepoint >= LARGE_ICON && cell.codepoint <= LARGE_ICON_BAR || cell.codepoint === LARGE_ICON_END_LOW)) {
          const moved = lead && x <= lead.end && cell.codepoint === LARGE_ICON_TEXT ? lead.shift : 0;
          this.paintIcon(cells, cols, x - 1, y, cw, ch, (m.shift + moved) * ratio, cell.codepoint);
        }
        if (cell && cell.codepoint >= SWITCH_OFF && cell.codepoint <= SWITCH_BUSY && x + SWITCH_COLS <= cols) {
          this.paintSwitch(cells, cols, x, y, cw, ch, m.shift * ratio, cell.codepoint);
        }
      }
    }
  }

  // A large icon: the glyph of the anchor cell at (x, y) on the icon scale,
  // centred on the anchor and mark cells, shift pixels below the row's middle.
  // A pill of the anchor's background sits behind it, as the active indicator
  // of a native tab bar does. The icon may reach into the rows
  // above and below only where they are the same surface as the cell
  // beside it, so it never covers a sheet or menu next to its row.
  paintIcon(cells, cols, x, y, cw, ch, shift, mark) {
    const anchor = cells[y * cols + x];
    if (!anchor || !anchor.codepoint) return;
    const ctx = this.ctx;
    const low = mark === LARGE_ICON_LOW || mark === LARGE_ICON_END_LOW;
    const hero = mark === LARGE_ICON_HERO;
    const cx = (x + 1) * cw;
    // The middle of the capital letters of the row, where the eye sees the
    // text beside the icon. A low icon stands between two rows.
    const cy = (y + (low ? 1 : 0.5)) * ch + shift;
    const reach = hero ? 2 : 1; // rows the glyph may reach above and below
    const surface = cells[y * cols + Math.max(0, x - 1)];
    const same = (row) => {
      const cell = row >= 0 && row < this.view.term.rows ? cells[row * cols + x] : null;
      return cell && surface && cell.bg_r === surface.bg_r && cell.bg_g === surface.bg_g && cell.bg_b === surface.bg_b;
    };
    let top = y;
    while (top > y - reach && same(top - 1)) top--;
    const lastRow = low ? y + 1 : y;
    let bottom = lastRow;
    while (bottom < lastRow + reach && same(bottom + 1)) bottom++;
    ctx.save();
    ctx.beginPath();
    ctx.rect((x - 4) * cw, top * ch, 10 * cw, (bottom - top + 1) * ch);
    ctx.clip();
    if (mark === LARGE_ICON_PILL) {
      const w = 7 * cw;
      const h = 1.9 * ch;
      ctx.fillStyle = `rgb(${anchor.bg_r},${anchor.bg_g},${anchor.bg_b})`;
      ctx.beginPath();
      ctx.roundRect(Math.round(cx - w / 2), Math.round(cy - h / 2), Math.round(w), Math.round(h), h / 2);
      ctx.fill();
    }
    const text = String.fromCodePoint(anchor.codepoint);
    ctx.font = `${Math.round(ch)}px ${this.view.term.options.fontFamily}`;
    const m = ctx.measureText(text);
    const inkW = m.actualBoundingBoxLeft + m.actualBoundingBoxRight;
    const inkH = m.actualBoundingBoxAscent + m.actualBoundingBoxDescent;
    let iconW = 2 * cw;
    let iconH = ch;
    let middle = cx;
    if (inkW > 0 && inkH > 0) {
      // One scale for every icon, as on the 24-pixel grid of a native icon
      // set: a picture is about 20 CSS pixels at the default phone text size
      // and a cross or an arrowhead stays as small beside it as it is drawn.
      // Only a glyph that is larger than its place is scaled down.
      // No icon is wider than its two cells, so its ink never passes the
      // margin that the text and the fields below it start on.
      let [grid, columns, rows] = [ICON_SCALE, 2, 1.4];
      if (mark === LARGE_ICON_PILL || mark === LARGE_ICON_BAR) columns = 2.5;
      if (hero) [grid, columns, rows] = [HERO_SCALE, 6, 3];
      if (mark === LARGE_ICON_TEXT) [grid, columns, rows] = [TEXT_ICON_SCALE, 2, 0.95];
      const scale = Math.min(grid, columns * cw / inkW, rows * ch / inkH);
      iconW = inkW * scale;
      iconH = inkH * scale;
      ctx.save();
      if (mark === LARGE_ICON_START) middle = x * cw + iconW / 2;
      if (mark === LARGE_ICON_END || mark === LARGE_ICON_END_LOW) middle = (x + 2) * cw - iconW / 2;
      ctx.translate(middle, cy);
      ctx.scale(scale, scale);
      ctx.fillStyle = `rgb(${anchor.fg_r},${anchor.fg_g},${anchor.fg_b})`;
      ctx.fillText(text, (m.actualBoundingBoxLeft - m.actualBoundingBoxRight) / 2, (m.actualBoundingBoxAscent - m.actualBoundingBoxDescent) / 2);
      ctx.restore();
    }
    const badge = x + 2 < cols ? cells[y * cols + x + 2] : null;
    if (!hero && badge && badge.codepoint >= LARGE_ICON_BADGE && badge.codepoint <= LARGE_ICON_BADGE + BADGE_MAX) {
      this.paintBadge(badge, anchor, middle + iconW / 2, cy - iconH / 2, ch);
    }
    ctx.restore();
  }

  // A native switch over SWITCH_COLS cells from (x, y): 1.6 times as wide as it
  // is tall, taller than its row, with a round knob that has the same space on
  // three sides. A soft shadow lifts the knob off a track that is on.
  paintSwitch(cells, cols, x, y, cw, ch, shift, mark) {
    const track = cells[y * cols + x];
    const knob = cells[y * cols + x + 1] || track;
    const ctx = this.ctx;
    const w = Math.round(SWITCH_COLS * cw);
    const h = Math.round(Math.min(w / 1.62, 2 * ch));
    const left = Math.round(x * cw);
    const top = Math.round((y + 0.5) * ch + shift - h / 2);
    const gap = Math.max(1, Math.round(h * 0.12));
    const r = h / 2 - gap;
    const cy = top + h / 2;
    let cx = left + h / 2;
    if (mark === SWITCH_ON) cx = left + w - h / 2;
    if (mark === SWITCH_BUSY) cx = left + w / 2;
    ctx.save();
    ctx.fillStyle = `rgb(${track.fg_r},${track.fg_g},${track.fg_b})`;
    ctx.beginPath();
    ctx.roundRect(left, top, w, h, h / 2);
    ctx.fill();
    ctx.fillStyle = `rgb(${knob.fg_r},${knob.fg_g},${knob.fg_b})`;
    if (mark === SWITCH_ON) {
      ctx.shadowColor = 'rgba(0,0,0,0.35)';
      ctx.shadowBlur = gap;
      ctx.shadowOffsetY = Math.max(1, gap / 3);
    }
    ctx.beginPath();
    ctx.arc(cx, cy, r, 0, 2 * Math.PI);
    ctx.fill();
    ctx.restore();
  }

  // A native tab bar badge on the top-right corner of an icon whose ink
  // ends at (right, top): a dot, or a pill with the count. The badge cell's
  // foreground fills it and its background, the surface around the icon,
  // writes the count. A thin ring of the icon's own background (the active
  // pill or the bar) keeps the badge clear of the glyph.
  paintBadge(cell, anchor, right, top, ch) {
    const ctx = this.ctx;
    const n = cell.codepoint - LARGE_ICON_BADGE;
    const ring = Math.max(1, Math.round(ch / 10));
    const fill = `rgb(${cell.fg_r},${cell.fg_g},${cell.fg_b})`;
    const around = `rgb(${anchor.bg_r},${anchor.bg_g},${anchor.bg_b})`;
    if (n === 0) {
      const r = Math.round(ch * 0.2);
      const bx = Math.round(right - r * 0.4);
      const by = Math.round(top + r * 0.4);
      ctx.fillStyle = around;
      ctx.beginPath();
      ctx.arc(bx, by, r + ring, 0, 2 * Math.PI);
      ctx.fill();
      ctx.fillStyle = fill;
      ctx.beginPath();
      ctx.arc(bx, by, r, 0, 2 * Math.PI);
      ctx.fill();
      return;
    }
    const label = n >= BADGE_MAX ? '99+' : String(n);
    const h = Math.round(ch * 0.95);
    ctx.font = `bold ${Math.round(h * 0.72)}px ${this.view.term.options.fontFamily}`;
    const w = Math.max(h, Math.round(ctx.measureText(label).width + h * 0.6));
    const bx = Math.round(right - h * 0.45);
    const by = Math.round(top - h * 0.3);
    ctx.fillStyle = around;
    ctx.beginPath();
    ctx.roundRect(bx - ring, by - ring, w + 2 * ring, h + 2 * ring, h / 2 + ring);
    ctx.fill();
    ctx.fillStyle = fill;
    ctx.beginPath();
    ctx.roundRect(bx, by, w, h, h / 2);
    ctx.fill();
    ctx.fillStyle = `rgb(${cell.bg_r},${cell.bg_g},${cell.bg_b})`;
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.fillText(label, bx + w / 2, by + h / 2 + Math.round(h * 0.04));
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

// ---------------------------------------------------------------------------
// The connection: pairing, connecting, reconnecting.

const MOVE_TIME = 45000; // ms for a shell at its new place to draw

class App {
  constructor() {
    this.client = null; // the link client, which a shell on this device does without
    this.view = new TerminalView(this);
    this.handle = null;
    this.device = null;
    this.pairCore = this.readPairingLink();
    this.retry = 0;
    this.retryTimer = 0;
    this.connected = false;
    this.deviceShell = new DeviceShell();
    this.local = false; // the shell of handle runs on this device
    this.download = null; // { have, size } while the shell for it arrives
    this.reported = 0;
    this.next = null; // the shell that takes over (move)
    this.used = false; // the person did something in this shell
    this.tabs = new BroadcastChannel('crude.shell'); // the other tabs of this device
    this.tabs.addEventListener('message', () => this.makeRoom());
    $('card-run-on').addEventListener('change', (event) => this.choose(event.target.value));
    this.view.onInput = (data) => {
      if (this.connected) this.handle?.input(data);
    };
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
    window.addEventListener('keydown', () => { this.used = true; }, { capture: true, passive: true });
    window.addEventListener('pointerdown', (event) => {
      this.used = true;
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
      this.needClient().then(() => this.openAddress());
    });
    if (location.hash) this.pairCore = this.readPairingLink();
    this.resume = sessionStorage.getItem('crude.open') === 'yes';
    this.callEnded = sessionStorage.getItem('crude.talking') === 'yes';
    if (!this.device) lastScreen.hide();
    if (lastScreen.shown) {
      this.resume = true; // the picture says that Crude goes on there
      this.showMoving(true);
    }
    if (this.device && this.wantsDevice() && (this.choice === 'device' || await this.deviceShell.downloaded())) await this.getReady();
    if (!this.device || !this.canRunHere()) await this.needClient();
    this.openAddress();
  }

  // needClient loads the client of a shell on the computer, and of pairing.
  async needClient() {
    this.clientJob ??= loadClient().catch((error) => { this.clientJob = null; throw error; });
    this.client = await this.clientJob;
  }

  // choice is where the person wants Crude to run: on this device, on the
  // computer, or auto: on this device as soon as its shell is here.
  get choice() {
    const choice = localStorage.getItem('crude.runOn');
    return choice === 'device' || choice === 'computer' ? choice : 'auto';
  }

  // choose keeps a new choice and follows it at once when it can.
  choose(choice) {
    localStorage.setItem('crude.runOn', choice);
    this.broken = false;
    this.reportRunOn();
    if (!this.connected) {
      if (this.device && !this.pairing) this.connect();
      return;
    }
    if (choice === 'computer') {
      if (this.local) this.move();
      return;
    }
    if (this.deviceShell.module) {
      if (choice === 'device' && !this.local) this.move();
      return;
    }
    this.fetchShell();
  }

  wantsDevice() { return this.choice !== 'computer' && this.deviceShell.supported && !this.broken; }

  // reportRunOn tells the shell where it runs, for Settings and the
  // connection details.
  reportRunOn() {
    if (!this.connected) return;
    this.handle?.event('run-on', JSON.stringify({
      choice: this.choice, now: this.local ? 'device' : 'computer', moving: this.next !== null, ...this.download,
      ready: this.deviceShell.module !== null, unsupported: !this.deviceShell.supported,
    }));
  }

  // prepare brings the shell for this device. show gets the part of 1 that is
  // here.
  prepare(show) {
    let started = null;
    return this.deviceShell.prepare((have, size) => {
      started ??= have;
      if (have === size && started === have) return; // it was here already
      this.download = { have, size };
      show(have / size, size);
      // One report for each percent is enough to draw a bar.
      const percent = Math.floor(100 * have / size);
      if (percent === this.reported) return;
      this.reported = percent;
      this.reportRunOn();
    }).finally(() => { this.download = null; });
  }

  // getReady brings the shell before the first connection. The person can
  // start on the computer and let the download go on.
  async getReady() {
    let skip;
    const skipped = new Promise((resolve) => { skip = resolve; });
    const text = (size) => `This ${thisDevice()} needs ${Math.round(size / 1048576)} MB once. After that Crude opens from here.`;
    let shown = false;
    const ready = this.prepare((part, size) => {
      if (this.connected) return fill($('download'), part);
      if (!shown) panel.show({ title: 'Getting Crude ready', text: text(size), progress: part, actions: [{ label: 'Use my computer for now', run: skip }] });
      shown = true;
      fill($('card-progress'), part);
    });
    const failed = ready.then(() => false, (error) => { console.warn('crude: no shell on this device', error); return true; });
    if (await Promise.race([failed, skipped.then(() => null)]) === true) this.lost();
    else if (!this.deviceShell.module) this.follow(ready);
  }

  // fetchShell brings the shell while Crude runs on the computer.
  fetchShell() {
    if (this.fetching || this.deviceShell.module || !this.wantsDevice()) return;
    // A person who saves data chooses This device before anything large comes.
    if (this.choice === 'auto' && navigator.connection?.saveData) return;
    this.follow(this.prepare((part) => fill($('download'), part)));
  }

  // follow shows a download that runs behind the shell, and what comes of it.
  follow(ready) {
    this.fetching = true;
    $('download').hidden = false;
    ready.then(() => {
      this.reportRunOn();
      if (this.local || this.sound?.call || !this.wantsDevice()) return;
      if (this.choice === 'device' || !this.used) this.move();
      else toast(`Crude can now run on this ${thisDevice()}.`, { label: 'Use it now', run: () => this.move() });
    }, (error) => {
      console.warn('crude: no shell on this device', error);
      this.lost();
    }).finally(() => {
      this.fetching = false;
      $('download').hidden = this.next === null;
    });
  }

  // lost goes on without a shell on this device until the page loads again.
  lost() {
    this.broken = true;
    if (this.choice === 'device') toast(`Crude could not start on this ${thisDevice()}. Your computer runs it for now.`);
  }

  // move opens the shell at its new place, in the workspace that is open now.
  // The old one stays on the screen until the new one draws.
  move() {
    if (!this.canRunHere() && !this.client) {
      this.needClient().then(() => this.move(), () => toast('Your computer did not answer. Crude stays here.'));
      return;
    }
    this.resume ||= this.used;
    this.next?.close();
    clearTimeout(this.movingTimer);
    const events = [];
    const local = this.canRunHere();
    const next = this.next = this.launch({ seed: this.device.seed, core: this.device.core }, local, (type, data) => {
      if (this.next !== next) return this.event(next, type, data);
      events.push([type, data]);
      if (type === 'closed' || type === 'output') this.showMoving(false);
      if (type === 'connected') this.greet(next); // its first picture is for this person
      if (type === 'closed') {
        this.next = null;
        next.close();
        console.warn('crude: the shell did not move', data);
        if (local) this.lost();
        else toast('Your computer did not answer. Crude stays here.');
        this.reportRunOn();
      } else if (type === 'output') {
        this.next = null;
        this.stop();
        this.handle = next;
        this.local = local;
        this.drawn = true;
        for (const event of events) this.event(next, ...event);
      }
    });
    this.showMoving(true);
    this.reportRunOn();
    // A computer that never answers must not leave the line running.
    this.movingTimer = setTimeout(() => {
      if (this.next !== next) return;
      this.next = null;
      next.close();
      this.showMoving(false);
      this.reportRunOn();
      toast(`Crude stays on ${this.local ? `this ${thisDevice()}` : 'your computer'}. The connection is too slow to move now.`);
    }, MOVE_TIME);
  }

  // showMoving runs a line along the top while another shell starts.
  showMoving(on) {
    $('download').classList.toggle('moving', on);
    $('download').hidden = !on && !this.fetching;
  }

  // greet tells a new shell who looks at it.
  greet(handle) {
    handle.event('pointer', this.pointer);
    if (notifications.state()) handle.event(notifications.state(), '');
  }

  canRunHere() { return this.wantsDevice() && this.deviceShell.module !== null; }

  // launch starts a shell and gives what it says to on, after it returned.
  launch(options, local, on) {
    const url = local ? location.origin + location.pathname : socketURL('terminal', location.href);
    return (local ? this.deviceShell : this.client).connect({ ...options, ...this.view.size(), url, device: this.device?.device, resume: this.resume,
      on: (type, data) => queueMicrotask(() => on(type, data)),
    });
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
      panel.show({ title: 'Part of the link is missing', text: this.scanHint() });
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

  // scanHint is how a person gets the code of the computer.
  scanHint() {
    return 'On your computer, open Remotes in Crude and choose Pair a device. ' +
      (thisDevice() === 'browser' ? 'Then open the link here.' : `Then scan the code with this ${thisDevice()}.`);
  }

  // askPair is the one question on this device. The link that was scanned names
  // the computer and proves it, so one tap is enough. At a plain address the
  // person gets the code first, or compares pictures on both screens. problem
  // is how the last attempt ended.
  askPair(problem = {}) {
    this.stop();
    const pinned = !!this.pairCore;
    const name = this.pendingName || this.device?.name || defaultDeviceName();
    const run = (typed) => this.pair(typed || name);
    panel.show({
      title: problem.title || (pinned ? `Pair this ${thisDevice()}?` : `This ${thisDevice()} is not paired`),
      text: pinned ? problem.text || 'It can then use Crude on your computer.' : [problem.text, this.scanHint()].filter(Boolean).join(' '),
      name,
      identity: pinned ? this.client.hostIdentity(this.pairCore) : null,
      secure: true,
      actions: [pinned ? { label: problem.title ? 'Try again' : 'Pair', primary: true, run } : { label: 'Pair without the code', run }],
    });
  }

  askRepair() {
    const name = this.device?.name || defaultDeviceName();
    panel.show({
      title: 'Pair with this computer instead?',
      text: `This ${thisDevice()} is paired with another computer. The new pairing replaces it.`,
      name,
      identity: this.client.hostIdentity(this.pairCore),
      secure: true,
      actions: [
        { label: 'Pair', primary: true, run: (typed) => this.pair(typed || name) },
        { label: 'Keep the other computer', run: () => { this.pairCore = ''; this.connect(); } },
      ],
    });
  }

  // showWait shows the pictures while the person answers on the computer.
  showWait(code, identity) {
    panel.show({
      title: 'Now look at your computer',
      text: 'If it shows these pictures, choose They match there.',
      code, identity, tone: 'wait', secure: true,
      actions: [{ label: 'Cancel', run: () => this.askPair() }],
    });
  }

  pair(name) {
    // The core accepts names of up to 64 bytes of UTF-8.
    const bytes = new TextEncoder();
    while (bytes.encode(name).length > 64) name = Array.from(name).slice(0, -1).join('');
    this.pendingName = name;
    panel.show({ title: 'Connecting…', text: 'Finding your computer.', tone: 'wait', secure: true });
    this.open({ pair: true, core: this.pairCore, name });
  }

  connect() {
    if (!this.device) {
      this.askPair();
      return;
    }
    if (lastScreen.shown) {
      // The picture of the last screen says it already, unless it takes long.
      clearTimeout(this.slowTimer);
      this.slowTimer = setTimeout(() => { if (lastScreen.shown) status('Connecting to your computer…'); }, 5000);
    } else if (!this.connectedOnce) panel.show({ title: 'Connecting…', tone: 'wait', secure: true, runOn: true });
    else if (!this.sound?.waiting) status('Reconnecting…');
    const call = this.sound?.waiting ? this.sound.call : null;
    this.open({ seed: this.device.seed, core: this.device.core, call });
  }

  open(options) {
    this.stop(!!options.call);
    if (!options.pair) this.tabs.postMessage('open');
    this.pairing = !!options.pair;
    this.local = !options.call && !options.pair && this.canRunHere();
    if (!this.local && !this.client) {
      this.needClient().then(() => { if (!this.handle) this.open(options); }, () => this.scheduleRetry());
      return;
    }
    this.drawn = false;
    // Dispatch after connect returns, even if the browser refuses the
    // socket synchronously. A stale event cannot reach a newer handle.
    const handle = this.launch(options, this.local, (type, data) => this.event(handle, type, data));
    this.handle = handle;
  }

  stop(keepingCall = false) {
    if (!keepingCall) this.sound?.close();
    this.view.plane.reset();
    this.next?.close();
    this.next = null;
    this.showMoving(false);
    this.files.clear();
    clearTimeout(this.retryTimer);
    this.retryTimer = 0;
    this.connected = false;
    const handle = this.handle;
    this.handle = null;
    handle?.close();
  }

  // makeRoom ends the shell of this tab, because the person opened Crude in
  // another one. Two shells with the identity of one device take the connection
  // from each other without end, and neither can be used.
  makeRoom() {
    if (this.pairing || !this.handle && !this.retryTimer) return;
    this.stop();
    status('');
    lastScreen.hide();
    this.showElsewhere();
  }

  showElsewhere(text) {
    panel.show({ title: 'Open in another tab', text: text || 'Crude is open in another tab on this device.', actions: [{ label: 'Use it here', primary: true, run: () => this.connect() }] });
  }

  event(handle, type, data) {
    if (handle !== this.handle) return;
    switch (type) {
      case 'pairing':
        if (this.pairCore) {
          // The link proved the computer before this event. Only the
          // computer still has to know this device, so only it asks.
          handle.answer(true);
          this.showWait(data, data);
          break;
        }
        panel.show({
          title: 'Do both screens match?',
          text: 'Your computer must show the same pictures in the same order.',
          code: data, identity: data, secure: true,
          actions: [
            { label: 'They match', primary: true, run: () => { handle.answer(true); this.showWait(data, data); } },
            { label: 'They don’t match', danger: true, run: () => handle.answer(false) },
          ],
        });
        break;
      case 'paired':
        this.device = { seed: data.seed, core: data.core, device: data.device, name: this.pendingName || defaultDeviceName() };
        this.pairCore = '';
        this.pairing = false;
        this.newPairing = true;
        store.save(this.device).catch((error) => toast('The pairing could not be saved: ' + error.message));
        break;
      case 'connected':
        this.connected = true;
        this.resume = true; // a shell that replaces this one goes on here
        this.connectedOnce ||= !this.local;
        this.retry = 0;
        sessionStorage.setItem('crude.open', 'yes');
        if (this.newPairing) {
          panel.show({ title: 'Paired', tone: 'good' });
          setTimeout(() => {
            if (handle !== this.handle || !this.connected) return;
            panel.hide();
            if (!touch.matches) this.view.focusKeyboard();
          }, 1100);
        } else if (!this.local && !this.sound?.waiting) panel.hide();
        this.newPairing = false;
        status('');
        this.view.plane.reset();
        this.view.scroller.end();
        this.view.images.clear();
        this.view.term.reset();
        this.view.refit();
        handle.resize(this.view.size());
        this.greet(handle);
        this.reportRunOn();
        this.fetchShell();
        $('notify-button').hidden = !notifications.supported || Notification.permission !== 'default';
        if (!touch.matches && $('overlay').hidden) this.view.focusKeyboard();
        if (this.chosen) {
          // Files chosen while the link was down (pickFiles).
          const { files, x, y, at } = this.chosen;
          this.chosen = null;
          if (Date.now() - at < 60000) this.files.offer(files, x, y);
        }
        break;
      case 'output':
        if (this.callEnded) {
          this.callEnded = false;
          sessionStorage.removeItem('crude.talking');
          toast('The call ended. Start Talk again.');
        }
        lastScreen.changed = true;
        if (lastScreen.shown) this.settle();
        // The shell of this device has nothing to show until it found the
        // computer.
        if (this.local && !this.drawn) {
          this.drawn = this.connectedOnce = true;
          panel.hide();
        }
        this.view.write(data);
        this.drawnOnce = true;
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
        this.copyText(handle, data);
        break;
      case 'keyboard':
        this.view.showKeyboard(Number(data) || 0);
        break;
      case 'pick':
        this.pickFiles(data.x, data.y);
        break;
      case 'run-on':
        this.choose(data);
        break;
      case 'ahead':
        this.view.scroller.ahead(JSON.parse(data));
        this.view.bars.update();
        break;
      case 'touch':
        this.view.showTouch(JSON.parse(data));
        break;
      case 'notify':
        notifications.show(data);
        break;
      case 'withdraw':
        notifications.withdraw(data);
        break;
      case 'sound': {
        // Voice: the shell uses this device's microphone and speakers.
        this.sound ??= new PageSound(bytes => this.handle?.audio?.(bytes), state => this.callState(state));
        const previous = this.sound.call;
        this.sound.handle(data);
        if (!previous && this.sound.call) sessionStorage.setItem('crude.talking', 'yes');
        if (previous && !this.sound.call) sessionStorage.removeItem('crude.talking');
        break;
      }
      case 'closed':
        this.closed(handle, data);
        break;
    }
  }

  // renew loads the page of the new Crude after an update. A person has
  // nothing to decide there: the drafts are on this device, and the picture of
  // the last screen stays until the new shell draws. When a page that was just
  // loaded still does not fit, the shell on the computer always does.
  renew() {
    const last = Number(sessionStorage.getItem('crude.renewed')) || 0;
    if (Date.now() - last > 60000) {
      sessionStorage.setItem('crude.renewed', String(Date.now()));
      location.reload();
      return true;
    }
    if (!this.local) return false;
    this.broken = true; // without a notice: Crude goes on, and the next load tries again
    this.connect();
    return true;
  }

  // settle puts the picture of the last screen away when the new one stands:
  // the pages that Crude goes through to the chat are not worth a flash.
  settle() {
    clearTimeout(this.slowTimer);
    this.settleBy ||= Date.now() + 1200;
    clearTimeout(this.settleTimer);
    this.settleTimer = setTimeout(() => {
      this.settleBy = 0;
      lastScreen.hide();
      this.showMoving(false);
      status('');
    }, Math.max(0, Math.min(160, this.settleBy - Date.now())));
  }

  // A dropped link does not end a conversation. A closed document does:
  // the next page can display a notice, but cannot open the old microphone.
  callState(state) {
    if (state === 'lost') {
      panel.show({ title: 'Connection lost. Connecting again…', tone: 'wait',
        actions: [{ label: 'End call', danger: true, run: () => this.sound?.end() }] });
      return;
    }
    panel.hide();
    if (state === 'ended' || state === 'stopped') {
      sessionStorage.removeItem('crude.talking');
      toast(state === 'stopped' ? 'The call ended.' : 'The call ended. Start Talk again.');
      if (!this.connected) status('Connection lost. Reconnecting…');
    }
  }

  closed(handle, end) {
    // The device shell keeps its own link alive inside the worker. If that
    // worker itself exits, there is no shell to reattach the microphone to.
    const hold = !this.local && end.reason === 'network' && this.sound?.suspend();
    if (!hold) this.sound?.close();
    this.view.plane.reset();
    console.info('crude: the shell ended', JSON.stringify(end));
    this.files.clear();
    handle.close();
    this.handle = null;
    this.connected = false;
    status('');
    const again = { label: 'Open Crude again', primary: true, run: () => this.connect() };
    switch (end.reason) {
      case 'broken':
        // The shell of this device failed. The computer can still run one.
        console.error('crude:', end.message);
        this.lost();
        this.connect();
        break;
      case 'exited':
        this.resume = false; // the person closed it: the next one starts with the choice
        sessionStorage.removeItem('crude.open');
        lastScreen.quit();
        panel.show({ title: 'Crude closed', text: end.message || 'The shell on the computer ended.', actions: [again] });
        break;
      case 'replaced':
        this.showElsewhere(end.message);
        break;
      case 'revoked':
      case 'failed':
        panel.show({ title: end.reason === 'failed' ? 'Crude stopped' : 'Disconnected', text: end.message, tone: 'bad', actions: [again] });
        break;
      case 'version':
        if (this.renew()) break;
        panel.show({ title: 'Crude was updated', text: end.message || 'Reload the page to get the new version.', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
        break;
      case 'refused':
        if (end.code === 'unknown_device') {
          store.forget();
          this.device = null;
          this.askPair({ text: 'Your computer removed it.' });
        } else if (end.code === 'version') {
          if (this.renew()) break;
          panel.show({ title: 'Crude was updated', text: 'Reload the page to get the new version.', actions: [{ label: 'Reload', primary: true, run: () => location.reload() }] });
        } else if (end.code === 'pairing_closed') {
          this.askPair({ title: 'The code expired', text: this.pairCore ? 'On your computer, choose New code. Then try again here.' : '' });
        } else if (end.code === 'pairing_refused') {
          this.askPair({ title: 'Not paired', text: 'The answer on your computer was no.' });
        } else if (this.pairing) {
          this.askPair({ title: 'Your computer is busy', text: 'Wait a minute, then try again.' });
        } else {
          this.scheduleRetry(end.message);
        }
        break;
      case 'mismatch':
        this.askPair({ title: 'Not paired', text: 'The pictures did not match. Nothing was shared.' });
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
        else this.askPair({ title: 'No answer from your computer', text: `Check that Crude runs there and that this ${thisDevice()} is on the same network.` });
    }
  }

  // A lost connection retries with growing pauses; going back online or
  // returning to the page retries at once.
  scheduleRetry(message) {
    clearTimeout(this.retryTimer);
    const delay = Math.min(30000, 1000 * 2 ** Math.min(this.retry, 5));
    this.retry++;
    if (this.connectedOnce) {
      if (!this.sound?.waiting) {
        status('Connection lost. Reconnecting…');
        panel.hide();
      }
    } else {
      panel.show({ title: 'Cannot reach Crude', text: message || 'The computer that runs Crude did not answer.', tone: 'bad', runOn: true, actions: [{ label: 'Try now', primary: true, run: () => this.connect() }] });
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

  // Attach in the composer: the device's own chooser (files, photos, the
  // camera) offers the chosen files as a drop on the composer cell, which
  // the shell reviews like any other drop. A chooser opens only during a
  // tap; if the request arrives after the tap expired, one more tap on a
  // native button opens it. A phone puts the page in the background while
  // its chooser is open, and the link can close then: the chosen files wait
  // for the next link to this device's shell, for a minute.
  pickFiles(x, y) {
    const input = $('file-input');
    input.value = '';
    input.onchange = () => {
      const files = Array.from(input.files || []);
      input.value = '';
      if (!files.length) return;
      if (this.connected) this.files.offer(files, x, y);
      else this.chosen = { files, x, y, at: Date.now() };
    };
    if (navigator.userActivation?.isActive !== false) {
      input.click();
      return;
    }
    panel.show({
      title: 'Attach files',
      text: 'Choose files, photos or a picture from the camera.',
      actions: [
        { label: 'Choose files', primary: true, run: () => { panel.hide(); input.click(); } },
        { label: 'Cancel', run: () => panel.hide() },
      ],
    });
  }

  async copyText(handle, text) {
    const current = () => this.connected && this.handle === handle && $('overlay').hidden;
    try {
      await navigator.clipboard.writeText(text);
      if (current()) toast('Copied');
    } catch {
      if (!current()) return;
      // An OSC 52 write may arrive after user activation expires. Never
      // reveal the contents of a blocked write without an explicit action.
      toast('The browser blocked the copy. ');
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = 'Show text';
      button.onclick = () => {
        if (!current()) return;
        $('toast').hidden = true;
        panel.show({
          title: 'Copy text',
          text: 'Use Copy on the selected text.',
          actions: [{ label: 'Done', run: () => { panel.hide(); this.view.focusKeyboard(); } }],
        });
        const field = document.createElement('textarea');
        field.readOnly = true;
        field.setAttribute('aria-label', 'Text to copy');
        field.value = text;
        $('card-text').append(field);
        field.focus();
        field.select();
      };
      $('toast').append(button);
    }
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

  // Back is the device's Back on a phone, which goes up one place; elsewhere
  // it is Esc.
  installBack() {
    const steps = new BackSteps(history);
    for (const type of ['pointerup', 'touchend', 'keydown']) window.addEventListener(type, () => steps.refill(), { capture: true, passive: true });
    window.addEventListener('popstate', () => {
      if (!steps.moved() || !this.connected) return;
      if (!$('more-keys').hidden) $('keys').querySelector('[data-key="more"]').click();
      else if (touch.matches) this.viewerEvent('gesture', '{"name":"back"}');
      else this.view.onInput('\x1b');
    });
  }

  installPage() {
    this.installBack();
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
    window.addEventListener('pagehide', () => {
      if (this.sound?.call) {
        this.callEnded = true;
        this.sound.fail(new Error('The call ended when the page closed.'));
        sessionStorage.setItem('crude.talking', 'yes');
      }
      this.stop();
    });
    document.addEventListener('visibilitychange', () => { if (document.hidden && this.drawnOnce) lastScreen.keep(this.view); });
    setInterval(() => { if (!document.hidden && this.drawnOnce) lastScreen.keep(this.view); }, 5000);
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
    const shown = lastScreen.show();
    await Promise.all([init(), loadFont(), shown]);
    const app = new App();
    await app.start();
  } catch (error) {
    console.error(error);
    fail(String(error && error.message || error));
  }
}

main();
