// Pixel-smooth scrolling. Crude moves its content by whole rows, as every
// terminal program does. The page knows where the finger is between two rows,
// so it asks for the next row a little early. It keeps the rows that Crude has
// drawn on one long strip and slides that strip under the finger. The text
// then moves by pixels, rows that were seen before come back at once, and a
// late frame fills in the edge without moving what is under the finger.

import { PictureRows, PLACEHOLDER } from './pictures.js';

const PAINT_BUDGET = 5; // ms per frame, leaving room for input and the visible terminal
const LEAD = 0.15; // rows: ask for the next row this much before the finger is there
const FOLLOW = 22; // ms: how fast the picture reaches a place that a late frame opened
export const GLIDE = 600; // ms that the slowest flick glides
export const GLIDE_MORE = 2400; // ms more for each row per ms of its speed
export const CURVE = 2.36; // how a glide slows down: the curve of Android's own lists
const CREEP = 0.016; // rows per ms: the slowest speed that a picture arrives with
const REST = 90; // ms for a late frame when the area was unknown
const END_WAIT = 260; // ms without a new row at the end of the content
const FIRST_WAIT = 2000; // the same while the delay of the link is not known
const SPREAD = 0.55; // part of the time between two frames that a slide takes
const MOST = 30; // rows asked for ahead of the frame
const PACE = 0.012; // per ms: how fast a glide changes its speed to what arrives
const BRAKE = 0.03; // per ms: how fast it slows down to its curve
const STORE = 70; // ms of rows that a glide keeps ahead, so that a late frame is not a stop
const OVERLAP = 4; // rows that two frames must share to be compared
const TILE = 12; // rows of one part of the strip
const TILES = 16; // parts that the strip keeps
const BATCH = 10; // rows of one drawing

// cellKeys sums up each cell of a frame, so that two frames can be compared.
// ink marks the cells with a character, and pictures the rows with a part of
// an image.
export function cellKeys(cells, cols, rows) {
  const keys = new Int32Array(cols * rows);
  const grounds = new Int32Array(cols * rows);
  const ink = new Uint8Array(cols * rows);
  const pictures = new Uint8Array(rows);
  for (let i = 0; i < keys.length; i++) {
    const cell = cells[i];
    const ground = cell.bg_r << 16 | cell.bg_g << 8 | cell.bg_b;
    let key = Math.imul(ground ^ 0x9e3779b9, 16777619);
    if (cell.codepoint > 32) {
      ink[i] = 1;
      if (cell.codepoint === PLACEHOLDER) pictures[Math.floor(i / cols)] = 1;
      key = Math.imul(key ^ cell.codepoint, 16777619);
      key = Math.imul(key ^ (cell.fg_r << 16 | cell.fg_g << 8 | cell.fg_b), 16777619);
    }
    keys[i] = key;
    grounds[i] = ground;
  }
  return { cols, rows, keys, grounds, ink, pictures };
}

// readRow counts the characters of row y in the frame after that moved by
// shift rows, that stand still, and that do neither. The last column has the
// scrollbar, which goes its own way.
function readRow(before, after, shift, y, left = 0, right = after.cols - 1) {
  const { cols, keys, ink } = after;
  let moved = 0;
  let still = 0;
  let other = 0;
  for (let x = left, i = y * cols + left, from = i + shift * cols; x < right; x++, i++, from++) {
    if (!ink[i]) continue;
    const here = keys[i] === before.keys[i];
    if (keys[i] === before.keys[from]) moved += here ? 0 : 1;
    else if (here) still++;
    else other++;
  }
  return { moved, still, other, moves: moved > 0 && moved >= other && moved >= still, breaks: moved < Math.max(other, still) && Math.max(other, still) > 2 };
}

// compare reads the frame after as the frame before with its content moved by
// shift rows. moved are the rows [top, bottom) that agree, and proof counts
// the characters that say so. A bar or a button that stands still over the
// content neither proves nor breaks it.
function compare(before, after, shift, area) {
  const { rows } = after;
  const top = area ? area.top : 0;
  const bottom = area ? area.bottom : rows;
  let best = null;
  let run = null;
  let proof = 0;
  let against = 0;
  for (let y = Math.max(top, top - shift); y < Math.min(bottom, bottom - shift); y++) {
    const { moved, still, other, moves, breaks } = readRow(before, after, shift, y, area?.left, area?.right);
    proof += moved;
    against += other + still;
    if (moves) {
      run ||= { top: y, bottom: y, proof: 0 };
      run.bottom = y + 1;
      run.proof += moved;
      if (!best || run.proof > best.proof) best = run;
    } else if (breaks) run = null;
  }
  if (!best) return null;
  const found = { shift, top: Math.max(0, Math.min(best.top, best.top + shift)), bottom: Math.min(rows, Math.max(best.bottom, best.bottom + shift)) };
  if (!area) return best.proof >= 3 ? { ...found, proof: best.proof } : null;
  if (proof <= against) return null;
  return { shift, ...(area.exact ? area : grow(before, after, shift, area)), proof };
}

// grow adds the rows beside the area that moved with it. A chat that starts
// at its end has empty rows there first.
function grow(before, after, shift, area) {
  let { top, bottom } = area;
  for (let y = top - 1; y >= 0 && y + shift >= 0 && y + shift < after.rows; y--) {
    const row = readRow(before, after, shift, y);
    if (row.breaks) break;
    if (row.moves) top = Math.max(0, Math.min(y, y + shift));
  }
  for (let y = bottom; y < after.rows && y + shift < after.rows && y + shift >= 0; y++) {
    const row = readRow(before, after, shift, y);
    if (row.breaks) break;
    if (row.moves) bottom = Math.min(after.rows, Math.max(y, y + shift) + 1);
  }
  return { top, bottom };
}

// scrollArea returns the rows and columns that Crude says a finger at a cell
// scrolls, where their content is and how far it goes, or null.
export function scrollArea(scrolls, { col, row }) {
  let found = null;
  for (const s of scrolls || []) {
    if (col <= s.x || col > s.x + s.w || row <= s.y || row > s.y + s.h) continue;
    if (!found || s.w * s.h < found.w * found.h) found = s;
  }
  return found && { step: found.step || 1, top: found.y, bottom: found.y + found.h, left: found.x, right: found.x + found.w, exact: true, offset: found.offset, max: found.max ?? found.content - found.h };
}

// findShift tells how many rows the content moved between two frames, down
// the content positive, and which rows [top, bottom) scroll. most limits the
// rows and their direction to what was asked for. It returns null when
// nothing moved.
export function findShift(before, after, most, area = null) {
  let best = null;
  for (let n = 1; n <= Math.abs(most); n++) {
    const found = compare(before, after, n * Math.sign(most), area);
    if (found && (!best || found.proof > best.proof)) best = found;
  }
  return best;
}

// findFixed returns the boxes [left, top, right, bottom) over the content
// that did not move with it, such as a round button.
export function findFixed(before, after, shift, area) {
  const { cols, keys, grounds } = after;
  const { left: first = 0, right: end = cols - 1 } = area;
  const counts = new Map();
  for (let y = area.top; y < area.bottom; y++) {
    for (let i = y * cols + first; i < y * cols + end; i++) counts.set(grounds[i], (counts.get(grounds[i]) || 0) + 1);
  }
  let page = grounds[area.top * cols + first];
  for (const [ground, count] of counts) if (count > counts.get(page)) page = ground;
  const boxes = [];
  for (let y = area.top; y < area.bottom; y++) {
    let left = -1;
    let right = -1;
    for (let x = first; x < end; x++) {
      const i = y * cols + x;
      const from = i + shift * cols;
      if (grounds[i] === page || keys[i] !== before.keys[i]) continue;
      if (y + shift >= area.top && y + shift < area.bottom && keys[i] === before.keys[from]) continue;
      if (left < 0) left = x;
      right = x + 1;
    }
    if (left < 0) continue;
    const last = boxes.at(-1);
    if (last?.bottom === y && last.left < right && left < last.right) {
      last.left = Math.min(last.left, left);
      last.right = Math.max(last.right, right);
      last.bottom = y + 1;
    } else boxes.push({ left, top: y, right, bottom: y + 1 });
  }
  // A row of a button that is like the next one also seems to move.
  const still = (y, { left, right }) => {
    if (y < area.top || y >= area.bottom) return false;
    for (let i = y * cols + left; i < y * cols + right; i++) if (grounds[i] === page || keys[i] !== before.keys[i]) return false;
    return true;
  };
  for (const box of boxes) {
    while (still(box.top - 1, box)) box.top--;
    while (still(box.bottom, box)) box.bottom++;
  }
  return { page, boxes };
}

// changedRows returns the rows of area that the strip does not have yet: rows
// that came in, that changed, or that a fixed box covered before. A large icon
// reaches into the rows beside it, so those are drawn again too.
export function changedRows(before, after, shift, area, covered) {
  const { cols, keys, pictures } = after;
  const { left = 0, right = cols - 1 } = area;
  const changed = new Uint8Array(area.bottom);
  for (let y = area.top; y < area.bottom; y++) {
    const from = y + shift;
    let same = !pictures[y] && from >= area.top && from < area.bottom && !covered.some((box) => from >= box.top && from < box.bottom);
    for (let x = left; same && x < right; x++) same = keys[y * cols + x] === before.keys[from * cols + x];
    if (!same) changed.fill(1, Math.max(area.top, y - 1), Math.min(area.bottom, y + 2));
  }
  const runs = [];
  for (let y = area.top; y < area.bottom; y++) {
    if (!changed[y]) continue;
    if (runs.at(-1)?.bottom === y) runs.at(-1).bottom = y + 1;
    else runs.push({ top: y, bottom: y + 1 });
  }
  return runs;
}

// Motion is where the content stands, in rows from where the finger took it,
// down positive. at is the row that Crude has drawn, asked the row that it was
// asked for, and shown the place on the screen. low to high are the places
// whose rows are on the strip.
export class Motion {
  // link is what earlier motions learned about the delay of frames.
  constructor(now, link = {}, area = null) {
    this.pitch = area?.step || 1;
    this.direct = !!area;
    this.link = link; // answer: ms a row takes to arrive; every: ms between frames
    this.speed = 0; // of the finger, rows per ms
    this.finger = 0; // the last place of the finger
    this.framed = 0; // when the last frame that moved came
    this.want = 0;
    this.asked = 0;
    this.at = 0;
    this.bounds(area);
    this.low = 0;
    this.high = 0;
    this.shown = 0;
    this.velocity = 0;
    this.pace = 0; // of the picture in a glide, rows per ms
    this.phase = 'drag';
    this.last = now;
    this.asks = []; // the rows without an answer: { to, at }
    this.since = 0; // when the last answer or the first of these asks was
    this.direction = 0;
    this.origin = 0;
    this.most = MOST; // rows between asked and at
  }

  // An area counts its position from the start of the content. The range then
  // does not depend on which came first, a frame or the state after it.
  bounds(area) {
    if (area) this.base ??= area.offset - this.at;
    this.min = area ? -this.base : -Infinity;
    this.max = area ? area.max - this.base : Infinity;
    if (this.phase === 'glide') this.end = this.limit(this.end);
  }

  limit(row) { return Math.min(this.max, Math.max(this.min, row)); }

  // A new drag takes the strip as it stands, including any fractional part
  // and any wheels still on their way from the last drag.
  grab(now) {
    this.phase = 'drag';
    this.origin = -this.shown;
    this.finger = this.want = this.shown;
    this.last = now;
    this.speed = this.pace = this.direction = 0;
  }

  // drag puts the content under the finger, now rows away from the start.
  drag(rows) {
    const want = this.limit(rows - this.origin);
    this.origin = rows - want; // turning at the edge needs no return trip
    if (this.direct) this.shown = want;
    if (want !== this.want) this.direction = Math.sign(want - this.want);
    this.want = want;
  }

  // flick lets the content go at a speed in rows per ms. It stops after a time,
  // on a whole row that is known from the start: it never creeps, and it needs
  // no last step to a row.
  flick(velocity) {
    this.velocity = Math.abs(velocity);
    this.direction = Math.sign(velocity);
    this.left = GLIDE + GLIDE_MORE * this.velocity; // ms until it stops
    this.lost = 0; // part of a row that late rows cost
    this.end = this.limit(Math.round((this.want + velocity * this.left / CURVE) / this.pitch) * this.pitch);
    if (this.end * this.direction < this.want * this.direction) this.end = this.want;
    this.phase = 'glide';
    if (this.direct) {
      this.pace = this.velocity;
      this.left = Math.min(this.left, CURVE * Math.abs(this.end - this.shown) / this.velocity);
    } else this.keepAsked();
  }

  // keepAsked lets a glide end no earlier than the rows that are on their way:
  // they are not sent back.
  keepAsked() {
    if ((this.asked - this.end) * this.direction > 0) this.end = this.asked;
  }

  // Spend only the continuous rows in front of a free glide. A late reply
  // shortens the throw rather than exposing a blank screen or extending its
  // duration. Distance lost while waiting is not replayed on the next frame.
  coast(dt) {
    const { direction, shown, left } = this;
    const ahead = (this.end - shown) * direction;
    if (ahead <= 0 || left <= 0) return this.halt();
    const room = this.buffer.room(shown, direction, ahead);
    const distance = ahead * (1 - Math.pow(Math.max(0, 1 - dt / left), CURVE));
    const budget = room < ahead ? room * (1 - Math.exp(-dt / STORE)) : distance;
    const step = Math.min(distance, budget, (this.pace + this.velocity * (1 - Math.exp(-PACE * dt))) * dt);
    if (dt) this.pace = step / dt;
    this.left -= dt;
    this.end -= direction * (distance - step);
    this.shown = this.want = shown + direction * step;
    if (this.left <= 0 || ahead - distance < 0.005) {
      this.shown = this.want = this.end;
      this.rest();
    }
  }

  // glide moves the picture by dt ms. It slows down on the curve from where it
  // is itself to the last row, so its speed has no step when it gets there.
  glide(dt) {
    const { direction, link: { every = 0 } } = this;
    const ahead = (this.end - this.shown) * direction;
    if (ahead <= 0) { this.halt(); return; }
    const here = this.direct ? ahead : Math.max(0, direction > 0 ? this.high - this.shown : this.shown - this.low);
    const curve = Math.min(CURVE * ahead / Math.max(dt, this.left), this.velocity * 1.5 + CREEP);
    // Rows come in lots of ten and more. The picture spends each lot until the
    // next one, at a speed that changes slowly, so no lot is a jerk.
    const rows = here >= ahead ? Infinity : here / Math.max(STORE, every * 1.4);
    if (curve <= rows) {
      this.left -= dt;
      const speed = Math.max(curve, this.pace * Math.exp(-BRAKE * dt));
      this.pace = curve < this.pace ? speed : this.pace + (curve - this.pace) * (1 - Math.exp(-PACE * dt));
    } else {
      // Rows that do not arrive as fast as the flick make it shorter, not
      // later: what the picture could not do is gone.
      this.pace += (rows - this.pace) * (1 - Math.exp(-PACE * dt));
      this.lost += Math.max(0, curve - this.pace) * dt;
      const lost = Math.floor(this.lost);
      this.lost -= lost;
      this.end -= direction * lost;
      this.keepAsked();
    }
    this.shown += direction * Math.min(here, Math.max(0, ahead), this.pace * dt);
    this.want = this.shown;
    if (this.left > 0 && (this.end - this.shown) * direction > 0.005) return;
    this.want = this.end;
    if (this.direct) this.shown = this.want;
    this.rest();
  }

  // halt stops a glide where the picture is.
  halt() {
    this.want = this.shown;
    this.rest();
  }

  // Only the terminal must settle on a whole item, never the picture.
  rest() {
    this.phase = 'rest';
  }

  get target() { return this.limit(Math.floor(this.want / this.pitch) * this.pitch); }

  // moved takes a frame in which the content moved by shift rows.
  moved(shift, now) {
    this.at += shift;
    this.low = Math.min(this.low, this.at);
    this.high = Math.max(this.high, this.at);
    const { link } = this;
    const learn = (name, time) => { link[name] = link[name] === undefined ? time : link[name] + (time - link[name]) * 0.25; };
    let asked = 0;
    while (this.asks.length && (this.at - this.asks[0].to) * shift >= 0) asked = this.asks.shift().at;
    if (asked) learn('answer', now - asked);
    this.since = now;
    if (this.framed && now - this.framed < 1000) learn('every', now - this.framed);
    this.framed = now;
    if (this.asked === this.at) this.asks = [];
  }

  // step moves the content to now. It returns the rows to ask for.
  step(now) {
    const dt = Math.min(64, Math.max(0, now - this.last));
    this.last = now;
    if (this.phase === 'drag' && dt) {
      this.speed += ((this.want - this.finger) / dt - this.speed) * 0.25;
      this.finger = this.want;
    }
    if (this.absolute) {
      if (this.phase === 'glide') this.coast(dt);
      // A fling can cover more than one prepared screen. Ask for the next
      // batch early, without skipping any of the rows leading up to it.
      let target = this.target;
      if (this.phase === 'glide') {
        const distance = (this.end - this.shown) * this.direction;
        const lead = Math.floor(Math.min(48, distance) / this.pitch) * this.pitch;
        target = this.limit(target + lead * this.direction);
        if ((this.asked - target) * this.direction > 0) return 0;
      }
      const ask = target - this.asked;
      this.asked = target;
      return ask;
    }
    const { answer, every = 0 } = this.link;
    if (this.asks.length && now - this.since > (this.direct || answer === undefined ? FIRST_WAIT : Math.min(FIRST_WAIT, Math.max(END_WAIT, answer * 4)))) this.stop();
    const room = LEAD + Math.abs(this.speed) * Math.min(500, answer ?? 60);
    let ask = 0;
    if (this.phase === 'rest') ask = this.target - this.asked;
    // The rows up to the end of a glide come early, so that nothing is left to
    // do while it slows down.
    else if (this.phase === 'glide') ask = this.end - this.asked;
    // Rows that were asked for early stay: a slower finger does not return them.
    else if (this.direction > 0) ask = Math.max(0, Math.ceil((this.want + room) / this.pitch) * this.pitch - this.asked);
    else if (this.direction < 0) ask = Math.min(0, Math.floor((this.want - room) / this.pitch) * this.pitch - this.asked);
    // Opposite wheel requests cannot cancel a frame already in flight. Wait
    // for the turn before sending the reverse. The picture never waits.
    const span = Math.max(1, Math.floor(this.most / this.pitch)) * this.pitch;
    ask = this.limit(Math.max(this.at - span, Math.min(this.at + span, this.asked + ask))) - this.asked;
    if (ask * (this.asked - this.at) < 0) ask = 0;
    if (ask) {
      this.asked += ask;
      if (!this.asks.length) this.since = now;
      this.asks.push({ to: this.asked, at: now });
    }
    if (this.phase === 'glide') {
      this.glide(dt);
      return ask;
    }
    if (this.direct) return ask;
    const { low, high } = this;
    const goal = this.phase === 'rest' && this.at === this.target ? this.want : Math.max(low, Math.min(high, this.want));
    // Under the finger the picture follows at once. Over a slow link it takes
    // the time until the next frame, so that it does not stop between two.
    const gap = goal - this.shown;
    const near = every < 34 && this.phase !== 'rest' && Math.abs(gap) < 0.6;
    const time = Math.max(this.phase === 'rest' ? REST / 3 : FOLLOW, Math.min(180, every < 34 ? 0 : every * SPREAD));
    const from = this.shown;
    this.shown = near ? goal : this.shown + gap * (1 - Math.exp(-dt / time));
    if (this.phase === 'rest' && dt) {
      // Rows that wait when a glide ends come in at the speed it had. All at
      // once would be a lurch.
      const most = Math.max(this.pace, CREEP) * dt;
      this.shown = from + Math.max(-most, Math.min(most, this.shown - from));
    }
    if (Math.abs(goal - this.shown) < 0.01) this.shown = goal;
    // A glide goes on at the speed that the picture has, not the finger.
    if (dt && this.phase === 'drag') this.pace += (Math.abs(this.shown - from) / dt - this.pace) * 0.3;
    return ask;
  }

  // stop ends at the edge of the content: no further row comes. A glide runs
  // out there.
  stop() {
    this.origin += this.want - this.at;
    this.asked = this.at;
    this.asks = [];
    if (this.phase === 'glide') {
      this.end = this.at;
      this.left = Math.min(this.left, CURVE * Math.abs(this.end - this.shown) / Math.max(this.pace, CREEP));
    } else {
      this.want = this.at;
      if (this.direct) this.shown = this.at;
    }
  }

  // done reports content at rest on a row that Crude has drawn.
  get done() { return this.phase === 'rest' && this.shown === this.want && this.at === this.target && (this.absolute || this.asked === this.at); }
}

// A surface can send styled rows before they enter the viewport. Keep the
// text in the range promised by termstream.AheadKeep, but only rasterize
// tiles near the finger. Coordinates on the strip stay put when the shell
// prepends history: only the absolute number of row zero changes.
const KEEP = 200;

export class Ahead {
  constructor(frame) {
    this.base = frame.offset;
    this.lines = new Map();
    this.update(frame);
  }

  update(frame) {
    if (this.frame) this.base += frame.moved || 0;
    if (frame.reset) this.lines.clear();
    for (const { first, count, ansi } of frame.rows || []) {
      const lines = ansi.split('\r\n');
      for (let i = 0; i < count; i++) this.lines.set(first + i - this.base, lines[i]);
    }
    this.frame = frame;
    this.at = frame.offset - this.base;
    for (const row of this.lines.keys()) {
      if (row < this.at - KEEP || row >= this.at + frame.h + KEEP || row + this.base >= frame.content) this.lines.delete(row);
    }
  }

  // Consecutive rows beyond the leading edge, measured from the exact
  // position of the picture. Stop at a gap, not just the last known row, and
  // at a row whose pictures are still being decoded.
  room(shown, direction, distance) {
    const first = direction > 0 ? Math.floor(shown) : Math.ceil(shown);
    const there = row => this.lines.has(row) && !this.waits?.(row);
    let edge = first;
    while ((edge - shown) * direction < distance && there(direction > 0 ? edge + this.frame.h : edge - 1)) edge += direction;
    return Math.max(0, (edge - shown) * direction);
  }

  // Bound positions by content, not by the last frame to arrive.
  bind(motion) {
    motion.absolute = true;
    motion.buffer = this;
    motion.min = -this.base;
    motion.max = motion.min + Math.max(0, this.frame.content - this.frame.h);
    motion.at = this.at;
    motion.want = motion.limit(motion.want);
    motion.shown = motion.limit(motion.shown);
    if (motion.phase === 'glide') motion.end = motion.limit(motion.end);
  }
}

function sameArea(a, b) {
  return a && b && a.top === b.top && a.bottom === b.bottom && a.left === b.left && a.right === b.right && a.step === b.step;
}

// SmoothScroll shows the motion over the terminal. view has metrics(), term,
// the image layer and mouse reports; ask(rows, cell) scrolls Crude.
export class SmoothScroll {
  constructor(view, ask, marks) {
    this.view = view;
    this.ask = ask;
    this.motion = null;
    this.link = {};
    this.serial = 0;
    this.waitFor = 0;
    this.box = document.createElement('div');
    this.box.className = 'scroller';
    this.box.hidden = true;
    this.strip = document.createElement('div');
    this.box.append(this.strip);
    this.tiles = new Map(); // by their place on the strip
    this.spare = []; // tiles to use again
    this.start = this.canvas(); // the frame that the finger took
    view.wrapper.append(this.box);
    this.tick = this.tick.bind(this);
    this.pictureRows = new PictureRows(view, marks);
    // Give a new press the next frame, before it becomes a tap or a drag.
    const contact = event => {
      this.pressed = event.touches.length > 0;
      if (!this.pressed) this.prepare();
    };
    for (const name of ['touchstart', 'touchend', 'touchcancel']) {
      view.wrapper.addEventListener(name, contact, { capture: true, passive: true });
    }
  }

  get active() { return !!this.motion && (!this.motion.done || this.pending); }

  // On a reversal the terminal can still show the target of the last ask
  // while a move away from it is in flight. Wait for the newest reply.
  get pending() { return !!this.motion?.absolute && (this.buffer.frame.serial || 0) < this.waitFor; }

  nextSerial(scroll = false) {
    this.serial++;
    if (scroll) this.waitFor = this.serial;
    return this.serial;
  }

  // A wheel strip has no surface id. Retire it when its viewport goes away.
  touch(state) {
    if (!this.motion || this.motion.absolute || !this.known) return;
    const area = scrollArea(state.scrolls, this.cell);
    if (!sameArea(this.known, area)) this.finish();
    else this.motion.bounds(area);
  }

  // An ahead event follows the output it describes. A different surface
  // must never inherit pixels or a fractional displacement from this one.
  ahead(frame) {
    const old = this.buffer?.frame;
    const settled = !this.active;
    this.serial = Math.max(this.serial, frame.serial || 0);
    if (old && (old.id !== frame.id || old.w !== frame.w || old.x !== frame.x || old.step !== frame.step)) this.end();
    if (!frame.id) return;
    if (!this.buffer) {
      this.buffer = new Ahead(frame);
      this.buffer.waits = row => {
        const line = this.tiles.get(Math.floor(row / TILE))?.lines.get(row);
        return !!line?.parts && !line.whole;
      };
    } else this.buffer.update(frame);
    // The path header of Files can appear or disappear during a drag.
    // Its position changes the clip, never the coordinates of the tiles.
    this.surface = scrollArea([frame], { col: frame.x + 1, row: frame.y + 1 });
    if (this.motion && !this.motion.absolute) return;
    if (frame.reset) this.clearTiles();
    const { motion, buffer } = this;
    if (motion) {
      if (settled && motion.at !== buffer.at) {
        this.finish(); // keyboard, search or follow-to-end moved the view
      } else {
        this.area = this.surface;
        this.fixed = this.controls();
        buffer.bind(motion);
        if (frame.moved) motion.asked = motion.at; // send the rebased target
        if (frame.reset) this.current();
        this.wake();
      }
    }
    this.prepare();
  }

  controls() {
    return (this.buffer.frame.fixed || []).map(({ x, y, w, h }) => ({ left: x, top: y, right: x + w, bottom: y + h }));
  }

  // stale reports a row whose copy on the strip is missing or old.
  stale(row) {
    const { lines } = this.buffer;
    if (!lines.has(row)) return false;
    const old = this.tiles.get(Math.floor(row / TILE))?.lines.get(row);
    return !old || !!old.dirty || old.text !== lines.get(row) ||
      !old.parts && (old.above !== lines.get(row - 1) || old.below !== lines.get(row + 1));
  }

  staleRows(first, last) {
    const rows = [];
    for (let row = first; row < last; row++) if (this.stale(row)) rows.push(row);
    return rows;
  }

  // The text can be here before its tile is ready. A flick may move several
  // rows between two background turns, including a partial row at either edge.
  paintVisible(from) {
    const rows = this.staleRows(Math.floor(from), Math.ceil(from + this.buffer.frame.h));
    if (!rows.length) return false;
    this.paintRows(rows);
    return true;
  }

  // Rows on the screen change all together in one frame, as a folder opens or
  // a reply grows. Rows around them are prepared in short turns, the closest
  // first. Pick from current data on every turn: no stale cursor survives a
  // reversal, resize or new surface.
  prepare() {
    if (!this.buffer || this.paintTurn || this.motion && !this.motion.absolute) return;
    this.paintTurn = requestAnimationFrame(() => {
      this.paintTurn = 0;
      if (!this.buffer || this.motion && !this.motion.absolute) return;
      const { at, frame: { h } } = this.buffer;
      const from = this.motion?.shown ?? at;
      const here = Math.floor(from), end = Math.ceil(from + h);
      if (!this.box.hidden && this.paintVisible(from)) return this.prepare();
      const dragging = this.motion?.phase === 'drag';
      if (this.pressed && !dragging) return;
      const range = Math.max(0, Math.floor(((TILES - 2) * TILE - h) / 2));
      const until = performance.now() + PAINT_BUDGET;
      const turn = (first, last) => {
        const rows = this.staleRows(first, last);
        if (!rows.length) return true;
        if (!dragging && navigator.scheduling?.isInputPending?.()) return false;
        const start = performance.now();
        this.paintRows(rows);
        const now = performance.now();
        return now + (now - start) < until;
      };
      for (let row = here; row < end; row += BATCH) if (!turn(row, Math.min(end, row + BATCH))) return this.prepare();
      for (let d = 0; d < range; d += BATCH) {
        if (!turn(end + d, end + d + BATCH) || !turn(here - d - BATCH, here - d)) return this.prepare();
      }
    });
  }

  // Rasterize rows, those that follow each other in one drawing with the row
  // before and after them: a large icon reaches into its neighbours. A row of
  // pictures reuses its decoded coordinates.
  paintRows(rows) {
    const { lines, frame: { w, x } } = this.buffer;
    const put = (row, line, paint) => {
      const place = Math.floor(row / TILE);
      const tile = this.tile(place);
      const ch = tile.element.height / TILE;
      paint(tile.ctx, x * tile.element.width / this.view.term.cols, (row - place * TILE) * ch, ch, tile);
      tile.lines.set(row, line);
    };
    let run = [];
    const flush = () => {
      if (!run.length) return;
      const texts = [];
      for (let i = -1; i <= BATCH; i++) texts.push(i <= run.length ? lines.get(run[0] + i) ?? '' : '');
      const { canvas, pictures } = this.view.renderRows(w, texts);
      run.forEach((row, i) => {
        const line = { text: lines.get(row), above: lines.get(row - 1), below: lines.get(row + 1), pictures };
        put(row, line, (ctx, left, top, ch) => ctx.drawImage(canvas, 0, (i + 1) * ch, canvas.width, ch, left, top, canvas.width, ch));
      });
      run = [];
    };
    for (const row of rows) {
      const text = lines.get(row);
      const old = this.tiles.get(Math.floor(row / TILE))?.lines.get(row);
      const parts = old?.text === text ? old.parts : this.pictureRows.read(w, text);
      if (parts) {
        flush();
        const line = { text, parts };
        put(row, line, (ctx, left, top, ch, tile) => {
          line.whole = this.pictureRows.paint(ctx, parts, left, top, tile.element.width / this.view.term.cols, ch, old);
        });
        continue;
      }
      if (run.length === BATCH || run.length && row !== run.at(-1) + 1) flush();
      run.push(row);
    }
    flush();
    this.keep();
  }

  // Fixed controls use the original screen coordinates, not the strip's.
  contains(x, y) {
    const { area } = this;
    if (!this.motion || this.box.hidden || !area || x < (area.left ?? 0) || x >= (area.right ?? this.view.term.cols - 1) || y < area.top || y >= area.bottom) return false;
    return !this.fixed.some(b => x >= b.left && x < b.right && y >= b.top && y < b.bottom);
  }

  offset(x, y) {
    return this.contains(x, y) ? this.motion.shown - this.motion.at : 0;
  }

  // A tap can hit part of a row outside the terminal. Give the shell the
  // content row itself, including any history inserted since the press.
  press(x, y) {
    if (!this.motion?.absolute || !this.contains(x, y)) return null;
    return { buffer: this.buffer, row: this.motion.shown + y - this.area.top, x: Math.floor(x), y: Math.floor(y) };
  }

  // Composite a resting strip into the same snapshot as the terminal.
  snapshot(ctx) {
    if (this.box.hidden) return;
    const { area, motion } = this;
    const cw = ctx.canvas.width / this.view.term.cols, ch = ctx.canvas.height / this.view.term.rows;
    const left = area.left || 0, right = area.right ?? this.view.term.cols - 1;
    ctx.save();
    ctx.beginPath();
    ctx.rect(left * cw, area.top * ch, (right - left) * cw, (area.bottom - area.top) * ch);
    for (const b of this.fixed) ctx.rect(b.left * cw, b.top * ch, (b.right - b.left) * cw, (b.bottom - b.top) * ch);
    ctx.clip('evenodd');
    ctx.fillStyle = this.page || this.view.term.options.theme.background;
    ctx.fillRect(0, 0, ctx.canvas.width, ctx.canvas.height);
    const top = motion.absolute ? area.top : 0;
    for (const [place, tile] of this.tiles) ctx.drawImage(tile.element, 0, Math.round((top + place * TILE - motion.shown) * ch));
    ctx.restore();
  }

  canvas() {
    const element = document.createElement('canvas');
    return { element, ctx: element.getContext('2d', { alpha: false }) };
  }

  // grab takes the content at a cell. The first movement uses the canvas
  // that is already on the screen, not the reply to a wheel request.
  grab(cell) {
    const { term, touchState } = this.view;
    const absolute = this.buffer && scrollArea([this.buffer.frame], cell);
    const area = absolute || scrollArea(touchState.scrolls, cell);
    this.cell = cell;
    if (this.motion && sameArea(area, this.area) && !!absolute === !!this.motion.absolute) {
      this.taken = this.motion.shown;
      this.motion.grab(performance.now());
      this.wake();
      return;
    }
    this.finish();
    if (!absolute) this.clearTiles();
    this.area = this.known = area;
    this.fixed = absolute ? this.controls() : [];
    this.drawn = !!area;
    const motion = this.motion = new Motion(performance.now(), this.link, area);
    if (absolute) {
      this.buffer.bind(motion);
      motion.asked = motion.shown = motion.at;
      motion.grab(performance.now());
    }
    this.taken = motion.shown;
    this.frame = cellKeys(term.wasmTerm.getViewport(), term.cols, term.rows);
    if (area) {
      motion.most = Math.max(1, Math.min(MOST, area.bottom - area.top - OVERLAP));
      this.ground(this.frame.grounds[area.top * term.cols + area.left]);
      this.current();
    } else {
      const source = term.renderer.getCanvas();
      const { element, ctx } = this.start;
      if (element.width !== source.width || element.height !== source.height) {
        element.width = source.width;
        element.height = source.height;
      }
      ctx.drawImage(source, 0, 0);
      ctx.drawImage(this.view.images.canvas, 0, 0);
    }
    this.wake();
  }

  ground(color) {
    this.page = `#${(color >>> 0).toString(16).padStart(6, '0')}`;
    this.box.style.background = this.page;
  }

  current() {
    const { motion, area } = this;
    const source = this.view.term.renderer.getCanvas();
    if (!motion.absolute) {
      this.draw(source, this.view.images.canvas, motion.at, [area]);
      return;
    }
    // A prepared tile already has the text under the fixed controls. Seed
    // only the missing rows from the terminal while more content arrives.
    const missing = [];
    for (let y = area.top; y < area.bottom; y++) {
      const row = motion.at + y - area.top;
      if (this.tiles.get(Math.floor(row / TILE))?.lines.has(row)) continue;
      if (missing.at(-1)?.bottom === y) missing.at(-1).bottom++;
      else missing.push({ top: y, bottom: y + 1 });
    }
    this.draw(source, this.view.images.canvas, motion.at - area.top, missing);
  }

  drag(rows) {
    this.motion?.drag(rows);
    this.place();
  }

  wake() { this.turn ||= requestAnimationFrame(this.tick); }

  // release lets the content glide at a speed in rows per ms, or rest.
  release(velocity) {
    if (!this.motion) return;
    if (velocity) this.motion.flick(velocity);
    else this.motion.rest();
  }

  // halt stops a glide under a new touch. It reports whether it did.
  halt() {
    if (this.motion?.phase !== 'glide') return false;
    this.motion.halt();
    return true;
  }

  // undo gives back the rows that were asked for, for a press that turned out
  // to be a tap.
  undo() {
    const m = this.motion;
    if (!m) return;
    m.shown = m.want = this.taken;
    m.rest();
    if (m.absolute) this.view.scrollToRow(this.cell, this.buffer.base + this.taken);
    else if (m.target !== m.asked) this.ask(m.target - m.asked, this.cell);
    m.asked = m.target;
    this.place();
    this.wake();
  }

  clearTiles() {
    for (const place of this.tiles.keys()) this.drop(place);
  }

  // The second finger takes the exact, possibly fractional strip position.
  // Flush its last target before the pinch so no wheel or glide follows it.
  takePlane(area) {
    const m = this.motion;
    if (!m?.absolute || !sameArea(this.area, scrollArea([area], this.cell))) return null;
    m.halt();
    const target = this.buffer.base + m.target;
    const shown = this.buffer.base + m.shown;
    if (m.asked !== m.target) this.view.scrollToRow(this.cell, target);
    this.finish();
    return { target, shown };
  }

  // finish hands the view back to the terminal. The absolute surface can
  // still have rows ready for the next drag.
  finish() {
    if (!this.motion) return;
    cancelAnimationFrame(this.turn);
    this.turn = 0;
    if (!this.motion.absolute) this.clearTiles();
    else this.cover(null);
    this.motion = null;
    this.box.hidden = true;
    this.view.placeGrips();
  }

  // The keyboard can change the grid height without changing content. Keep
  // the text in that case, even if the device pixels per row changed.
  resize() {
    this.finish();
    this.clearTiles();
    this.prepare();
  }

  // A Kitty cell can arrive before decoding finishes. Invalidate those
  // lines only; prepare coalesces many images arriving in the same frame.
  picturesChanged(id) {
    if (!this.buffer || this.motion && !this.motion.absolute) return;
    for (const tile of this.tiles.values()) {
      for (const line of tile.lines.values()) {
        const affected = line.parts ? line.parts.some(part => !id || part.id === id) :
          id ? line.pictures.has(id & 0xffffff) : line.pictures.size;
        if (!affected) continue;
        line.dirty = true;
        this.prepare();
      }
    }
  }

  end() {
    this.finish();
    cancelAnimationFrame(this.paintTurn);
    this.paintTurn = 0;
    this.pictureRows.clear();
    this.buffer = null;
    this.waitFor = 0;
    this.clearTiles();
  }

  // follow takes the terminal's new frame, before the browser shows it.
  follow(cells) {
    const { motion } = this;
    if (!motion || motion.absolute) return;
    const { cols, rows } = this.view.term;
    const before = this.frame;
    if (before.rows !== rows || before.cols !== cols) {
      this.end(); // the grid changed under the finger
      return;
    }
    const after = cellKeys(cells, cols, rows);
    const most = motion.asked - motion.at;
    const found = most ? findShift(before, after, most, this.area) : null;
    // A frame that shows a part of a change can match nothing. The next one is
    // then read against the last one that did.
    if (!found && most && !this.area) return;
    const shift = found?.shift || 0;
    let covered = this.fixed;
    if (found) {
      const first = !this.drawn;
      this.drawn = true;
      const area = this.area || found;
      const grown = this.known || { top: Math.min(area.top, found.top), bottom: Math.max(area.bottom, found.bottom) };
      const { page, boxes } = findFixed(before, after, shift, grown);
      this.area = grown;
      this.fixed = boxes;
      if (first) {
        this.ground(page);
        this.draw(this.start.element, null, 0, [grown]);
      }
      if (first || grown.top < area.top || grown.bottom > area.bottom) covered = [grown];
      motion.most = Math.max(1, Math.min(MOST, grown.bottom - grown.top - OVERLAP));
      motion.moved(shift, performance.now());
      motion.bounds(scrollArea(this.view.touchState.scrolls, this.cell));
    } else if (most && this.missed(before, after)) return;
    this.frame = after;
    if (!this.drawn) return;
    this.draw(this.view.term.renderer.getCanvas(), this.view.images.canvas, motion.at, changedRows(before, after, shift, this.area, covered));
    this.keep();
    this.place();
  }

  // missed reports that much of the content changed while a move is expected,
  // so that it did move, but this frame does not show how far.
  missed(before, after) {
    if (!this.area) return false;
    let changed = 0;
    for (let y = this.area.top; y < this.area.bottom; y++) {
      const { left = 0, right = after.cols - 1 } = this.area;
      for (let x = left, i = y * after.cols + left; x < right; x++, i++) {
        if (after.keys[i] !== before.keys[i]) { changed++; break; }
      }
    }
    return changed * 2 > this.area.bottom - this.area.top;
  }

  // tile returns the part of the strip at a place.
  tile(place) {
    let tile = this.tiles.get(place);
    if (tile) return tile;
    tile = this.spare.pop() || this.canvas();
    const source = this.view.term.renderer.getCanvas();
    const { rows } = this.view.term;
    const { element, ctx } = tile;
    const height = source.height / rows * TILE;
    if (element.width !== source.width || element.height !== height) {
      element.width = source.width;
      element.height = height;
    }
    const cell = this.view.metrics().height;
    element.style.width = source.style.width;
    element.style.height = `${TILE * cell}px`;
    element.style.top = `${place * TILE * cell}px`;
    ctx.fillStyle = this.page || this.view.term.options.theme.background;
    ctx.fillRect(0, 0, element.width, element.height);
    tile.lines = new Map();
    this.tiles.set(place, tile);
    this.strip.append(element);
    return tile;
  }

  drop(place) {
    const tile = this.tiles.get(place);
    this.tiles.delete(place);
    tile.element.remove();
    if (this.spare.length < TILES) this.spare.push(tile);
  }

  // keep lets the parts go that are furthest away.
  keep() {
    const { motion } = this;
    const area = motion ? this.area : this.surface;
    while (this.tiles.size > Math.max(TILES, Math.ceil((area.bottom - area.top) / TILE) + 2)) {
      const places = [...this.tiles.keys()].sort((a, b) => a - b);
      const middle = (area.bottom - area.top) / 2 + (motion && !motion.absolute ? area.top : 0);
      const here = ((motion?.shown ?? this.buffer.at) + middle) / TILE;
      const first = here - places[0] > places.at(-1) + 1 - here;
      this.drop(first ? places[0] : places.at(-1));
      if (!motion || motion.absolute) continue;
      if (first) motion.low = Math.max(motion.low, Math.min(motion.at, (places[0] + 1) * TILE - area.top));
      else motion.high = Math.min(motion.high, Math.max(motion.at, places.at(-1) * TILE - area.bottom));
    }
  }

  // draw puts rows of a frame on the strip, without what stands still over
  // them.
  draw(source, images, at, runs) {
    const { cols, rows } = this.view.term;
    const width = source.width / cols;
    const height = source.height / rows;
    const put = (left, top, right, bottom) => {
      for (let y = top; y < bottom;) {
        const place = Math.floor((at + y) / TILE);
        const end = Math.min(bottom, (place + 1) * TILE - at);
        const { ctx } = this.tile(place);
        const part = [left * width, y * height, (right - left) * width, (end - y) * height];
        const down = (at + y - place * TILE) * height;
        ctx.drawImage(source, ...part, part[0], down, part[2], part[3]);
        if (images) ctx.drawImage(images, ...part, part[0], down, part[2], part[3]);
        y = end;
      }
    };
    for (const { top, bottom } of runs) {
      let y = top;
      for (const box of this.fixed) {
        if (box.bottom <= y || box.top >= bottom) continue;
        const from = Math.max(y, box.top);
        const to = Math.min(bottom, box.bottom);
        if (from > y) put(0, y, cols, from);
        if (box.left > 0) put(0, from, box.left, to);
        if (box.right < cols) put(box.right, from, cols, to);
        y = to;
      }
      if (y < bottom) put(0, y, cols, bottom);
    }
  }

  tick(now) {
    const { motion } = this;
    if (!motion) return;
    this.turn = 0;
    const rows = motion.step(now);
    if (motion.absolute) {
      if (rows) {
        const row = motion.phase === 'glide' ? motion.asked : motion.want;
        this.view.scrollToRow(this.cell, this.buffer.base + row);
      }
      this.prepare();
    } else if (rows) this.ask(rows, this.cell);
    this.place();
    if (!this.active) {
      if (!this.drawn || motion.shown === motion.at) this.finish();
      else this.view.placeGrips();
      return;
    }
    if (!motion.absolute || motion.phase !== 'rest') this.wake();
  }

  // Absolute surfaces use their own styled rows and never copy the covered
  // text. A wheel strip still needs the entire terminal to build its tiles.
  cover(area, fixed) {
    const { term } = this.view;
    if (term.renderer.setCover(term.wasmTerm, area, fixed)) this.view.followFrame();
  }

  // place slides the strip inside the rows that scroll. What stands still
  // over them shows through a hole.
  place() {
    const { motion, area, box, fixed } = this;
    if (!motion || !this.drawn) return;
    if (motion.absolute) this.paintVisible(motion.shown);
    const { height, width } = this.view.metrics();
    const shape = JSON.stringify([area, fixed]);
    if (box.hidden || shape !== this.shape) {
      this.shape = shape;
      if (motion.absolute) this.cover(area, fixed);
      const canvas = this.view.term.renderer.getCanvas().getBoundingClientRect();
      const wrapper = this.view.wrapper.getBoundingClientRect();
      const { left = 0, right = this.view.term.cols - 1 } = area;
      const from = left * width;
      const across = right * width;
      const high = (area.bottom - area.top) * height;
      box.style.left = `${canvas.left - wrapper.left}px`;
      box.style.top = `${canvas.top - wrapper.top + area.top * height}px`;
      box.style.width = `${across}px`;
      box.style.height = `${high}px`;
      const holes = fixed.map((hole) => {
        const [l, t, r, b] = [hole.left * width, (hole.top - area.top) * height, hole.right * width, (hole.bottom - area.top) * height];
        return `M${l} ${t}H${r}V${b}H${l}Z`;
      });
      box.style.clipPath = holes.length || from ? `path(evenodd, "M${from} 0H${across}V${high}H${from}Z${holes.join('')}")` : '';
    }
    // Whole pixels of the screen: between two of them the text would be
    // blurred, and shimmer while a glide slows down.
    const ratio = window.devicePixelRatio || 1;
    const top = motion.absolute ? 0 : area.top;
    this.strip.style.transform = `translate3d(0, ${Math.round((-motion.shown - top) * height * ratio) / ratio}px, 0)`;
    this.view.bars?.update();
    if (box.hidden) {
      box.hidden = false;
      this.view.placeGrips();
    }
  }
}
