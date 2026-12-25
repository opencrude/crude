// Hardware keys already consumed by Ghostty do not produce a beforeinput.
// Let Ghostty commit IME composition once, on compositionend, and handle paste.
export function softKey(event) {
  if (event.defaultPrevented || event.isComposing) return '';
  switch (event.inputType) {
    case 'insertText': return event.data || '';
    case 'insertLineBreak':
    case 'insertParagraph': return '\r';
    case 'deleteContentBackward': return '\x7f';
    case 'deleteContentForward': return '\x1b[3~';
    default: return '';
  }
}

// Pointer capture clamps a drag to the last cell. File offers must instead
// reject gutters: they are not a destination in the adjacent pane.
export function gridPoint(x, y, cell, grid, clamp = true) {
  const col = Math.floor(x / cell.width) + 1, row = Math.floor(y / cell.height) + 1;
  if (!clamp && !(col >= 1 && row >= 1 && col <= grid.cols && row <= grid.rows)) return null;
  return { col: Math.min(grid.cols, Math.max(1, col)), row: Math.min(grid.rows, Math.max(1, row)) };
}

// The terminal and the image layer share whole device-pixel cells. Fit
// the actual viewport, including fractional CSS pixels. A short grid has
// a one-line header: keep a small tap inset above it. An on-screen keyboard
// makes the screen shorter, but the header stays: `keep` is the top of the
// grid without the keyboard, so nothing moves when it comes up.
export function fitGrid(rect, cell, ratio, touch, keep) {
  const width = Math.round(rect.width * ratio), height = Math.round(rect.height * ratio);
  const cw = Math.max(1, Math.round(cell.width * ratio));
  const ch = Math.max(1, Math.round(cell.height * ratio));
  const kept = touch && keep !== undefined ? Math.round(keep * ratio) : -1;
  const inset = kept >= 0 ? Math.min(kept, height - ch) : touch && height < 28 * ch ? Math.round(10 * ratio) : 0;
  const cols = Math.max(2, Math.floor(width / cw));
  const rows = Math.max(1, Math.floor((height - inset) / ch));
  // When short, the inset is part of the header's tap target (cellAt
  // clamps the gutter to the first row). Leave the rest under the dock.
  const top = touch ? Math.max(0, Math.min(height - rows * ch, kept >= 0 ? kept : inset || Math.floor((height - rows * ch) / 2))) / ratio : 0;
  return { cols, rows, top };
}

// Finger reads one finger from its press to its release. A finger is never
// still: it rolls while it taps. So a press that slips a little stays a tap,
// or a long press, until something on the screen moved. A drag up or down
// scrolls by rows and parts of them; a clearly sideways drag is reported in columns from
// where it became one, so what follows the finger does not jump. On an area
// that follows fingers (a page, picture or scene) both are a pan: parts of
// cells, each way that the area can move. On an area to draw in every step is
// a point of a stroke. The stroke starts with the first step, not the press,
// so that a second finger can still come to move the page.
const SCROLL_SLIP = 6; // CSS pixels up or down before a press is a drag
const SIDE_SLIP = 16; // sideways: a thumb slips further that way
const PEN_SLIP = 2; // a pen draws small letters
const TAP_TIME = 350; // ms: a press this short that moved less than a row is a tap that rolled
const FLICK = 0.4; // pixels per ms: a finger this fast throws, it does not tap

export class Finger {
  constructor(x, y, at, cell, area) {
    Object.assign(this, { x, y, cell, area, axis: '', columns: 0, held: false, at, far: 0 });
    this.track = [{ x, y, at }];
  }

  // move returns how many rows the content scrolls from where the drag began,
  // or the columns of a sideways drag when they changed, or the way of a pan;
  // null when nothing moves yet.
  move(x, y, at) {
    this.track.push({ x, y, at });
    while (this.track.length > 2 && at - this.track[0].at > 90) this.track.shift();
    const dx = x - this.x, dy = y - this.y;
    this.far = Math.max(this.far, Math.abs(dy));
    if (this.area?.draws) {
      if (!this.axis && Math.hypot(dx, dy) < PEN_SLIP) return null;
      const first = !this.axis;
      this.axis = 'draw';
      return { draw: first ? [[this.x, this.y], [x, y]] : [[x, y]] };
    }
    if (!this.axis) {
      // A thumb scrolls in an arc: only a clearly sideways start is one.
      if (Math.abs(dx) > 1.3 * Math.abs(dy)) {
        if (Math.abs(dx) < SIDE_SLIP) return null;
        this.axis = 'x';
        this.from = x;
      } else {
        if (Math.abs(dy) < SCROLL_SLIP) return null;
        this.axis = 'y';
        // Chrome can coalesce a whole row into the first move. The slip
        // decides the axis, not the distance the finger travelled.
        this.from = this.y;
      }
      if (this.area && (this.axis === 'x' ? this.area.columns : this.area.rows)) {
        this.axis = 'pan';
        this.start = { x, y };
      }
    }
    if (this.axis === 'pan') return { pan: this.panned(x - this.start.x, y - this.start.y) };
    if (this.axis === 'x') {
      const columns = Math.round((x - this.from) / this.cell.width);
      if (columns === this.columns) return null;
      this.columns = columns;
      return { columns };
    }
    const starts = !this.scrolled;
    this.scrolled = true;
    return { scroll: (this.from - y) / this.cell.height, starts };
  }

  // panned is a way in cells, only where the area can move.
  panned(dx, dy) {
    return { columns: this.area.columns ? dx / this.cell.width : 0, rows: this.area.rows ? dy / this.cell.height : 0 };
  }

  // end tells what the release means: a tap, or the speed the finger left
  // with in pixels per ms, right and down positive. A finger that rested
  // first has no speed.
  end(at) {
    const from = this.track[0], to = this.track[this.track.length - 1];
    const time = to.at - from.at;
    const speed = (distance) => (time > 0 && at - to.at < 50 ? distance / time : 0);
    const vx = speed(to.x - from.x), vy = speed(to.y - from.y);
    const tap = !this.held && this.axis !== 'x' && this.axis !== 'pan' && this.axis !== 'draw' && (!this.scrolled || this.far < this.cell.height && at - this.at < TAP_TIME) && Math.abs(vy) < FLICK;
    return { tap, vx, vy };
  }
}

// inArea returns the area that holds the zero-based cell, or undefined.
export function inArea(areas, x, y) {
  return areas?.find((a) => x >= a.x && y >= a.y && x < a.x + a.w && y < a.y + a.h);
}

// Picks follows the fingers that select text: the one of a long press, a
// second one that comes to help, and fingers on the handles. Each has a place
// (0 or 1) that Crude knows it by.
export class Picks {
  constructor() { this.fingers = new Map(); }
  get size() { return this.fingers.size; }
  // add takes a finger, or returns undefined when two are down. aim is from
  // the finger to the text that it moves: a handle hangs below its text.
  add(id, aim = { x: 0, y: 0 }) {
    if (this.fingers.size > 1) return undefined;
    const taken = [...this.fingers.values()].some((f) => f.place === 0);
    const finger = { place: taken ? 1 : 0, aim, at: '' };
    this.fingers.set(id, finger);
    return finger;
  }
  // moved reports a finger that reached another cell.
  moved(finger, cell) {
    const at = `${cell.col},${cell.row}`;
    if (finger.at === at) return false;
    finger.at = at;
    return true;
  }
  // remove lets a finger go. It reports the last one.
  remove(id) { return this.fingers.delete(id) && this.fingers.size === 0; }
}

// SoftKeyboard follows the on-screen keyboard of a touch screen. The browser
// tells only the focus and the height that is left.
export class SoftKeyboard {
  constructor() { this.up = false; }
  // follow returns null while nothing changed, else the new state. When the
  // person closed the keyboard (Back), the text still has the focus and would
  // bring the keyboard up again at the next tap, wherever that tap lands:
  // release asks the page to end the focus.
  follow(focused, height, screenHeight) {
    const up = focused && height < screenHeight * 0.72;
    if (up === this.up) return null;
    this.up = up;
    return { state: up ? 'shown' : 'gone', release: !up && focused };
  }
}

// BackSteps keeps steps in the browser's history, so that Back goes to Crude
// instead of leaving the page. A browser skips the steps that a page adds
// without the person, so the page adds them during a touch or a key (refill).
// Several steps let Back be pressed again and again. They run out only when
// nothing else is touched, and then Back leaves the page.
export class BackSteps {
  static count = 5;
  constructor(history) {
    this.history = history;
    this.step = history.state?.crude || 0;
  }
  refill() {
    while (this.step < BackSteps.count) this.history.pushState({ crude: ++this.step }, '');
  }
  // moved reads the place after a popstate event. It reports a step back;
  // Forward does nothing.
  moved() {
    const before = this.step;
    this.step = this.history.state?.crude || 0;
    return this.step < before;
  }
}

// FileOffer gives files to Crude. The page can read only File objects in this
// user gesture. The shell can request the next window of the next item, not an
// arbitrary path. Keep each response well below the terminal link's input
// queue, even on a slow link.
export class FileOffer {
  constructor(send, notify) {
    this.send = send;
    this.notify = notify;
  }

  clear() {
    clearTimeout(this.timer);
    this.active = null;
  }

  offer(files, x, y) {
    if (this.active) return this.notify('Finish the current transfer first.');
    if (!files.length || files.length > 128 || files.some(f => f.size > 64 * 1024 * 1024)) {
      return this.notify('Choose up to 128 files, each up to 64 MiB.');
    }
    const list = new Blob([files.map(f => 'file:///' + encodeURIComponent(f.name)).join('\r\n')]);
    if (list.size > 128 * 1024) return this.notify('Drop fewer files at a time.');
    const id = crypto.getRandomValues(new Uint32Array(1))[0] || 1;
    this.active = {id, items: [list, ...files], item: 0, offset: 0, busy: false};
    this.send(`\x1b]72;t=M:o=1:x=${x}:y=${y}:i=${id};text/uri-list\x1b\\`);
    this.expire();
  }

  expire() {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      if (this.active) this.send(`\x1b]72;t=R:i=${this.active.id};ETIMEDOUT\x1b\\`);
      this.clear();
    }, 180000);
  }

  async request(command) {
    const offer = this.active;
    if (!offer) return;
    if (command === `t=r:o=0:i=${offer.id}` || command === `t=r:o=1:i=${offer.id}`) {
      this.clear();
      return;
    }
    const {item, offset, id} = offer;
    const file = offer.items[item];
    if (offer.busy || !file || command !== `t=r:x=1${item ? ':y=' + item : ''}:p=${offset}:i=${id}`) return;
    offer.busy = true;
    this.expire();
    try {
      const end = Math.min(file.size, offset + 192 * 1024);
      const data = new Uint8Array(await file.slice(offset, end).arrayBuffer());
      if (this.active !== offer) return;
      if (data.length !== end - offset) throw new Error('incomplete file');
      const prefix = `\x1b]72;t=r:x=1${item ? ':y=' + item : ''}:i=${id}:s=${file.size}:p=`;
      const frames = [];
      for (let i = 0; i < data.length; i += 3072) {
        const payload = btoa(String.fromCharCode(...data.subarray(i, i + 3072)));
        frames.push(`${prefix}${offset + i};${payload}\x1b\\`);
      }
      if (end === file.size) {
        frames.push(`${prefix}${end};\x1b\\`);
        offer.item++;
        offer.offset = 0;
      } else {
        offer.offset = end;
      }
      offer.busy = false;
      this.send(frames.join(''));
    } catch {
      if (this.active !== offer) return;
      this.clear();
      this.send(`\x1b]72;t=R:i=${id};EIO\x1b\\`);
    }
  }
}
