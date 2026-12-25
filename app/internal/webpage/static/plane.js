// A page is a plane of already decoded pictures. All positions are in cells;
// only finger distances and canvas edges are measured in pixels. The shell
// receives one transform per gesture, not a series of intermediate layouts.

import { CURVE, GLIDE, GLIDE_MORE } from './scroll.js';

const LOOK = 120;
const SETTLE = 120;
const DOUBLE = 280;
const DOUBLE_ZOOM = 2.2;
const FADE = 80;

// Move the point under start to now, scaling about that point. All three
// positions refer to the same content, even after a change of finger count.
export function transform(from, start, now, scale) {
  const ratio = scale / from.scale;
  return { scale, x: (from.x + start.x) * ratio - now.x, y: (from.y + start.y) * ratio - now.y };
}

// The excess over a limit has diminishing returns. On release the same
// bounds apply without the stretch.
function limit(value, min, max, stretch = 0) {
  const end = Math.max(min, Math.min(max, value));
  const extra = value - end;
  return stretch ? end + extra / (1 + Math.abs(extra) / stretch) : end;
}

// Work in the coordinate system of the first drawing. Narrow pages are
// centred, including when a gesture zooms out past fit width.
export function bounded(source, area, pose, elastic) {
  if (source.free) return pose;
  const ratio = pose.scale / source.scale;
  if (source.actual) {
    const axis = (value, size, picture, window) => {
      const centre = (size * ratio - window) / 2;
      const reach = Math.max(0, picture * ratio - window) / 2;
      return limit(value, centre - reach, centre + reach, elastic ? window * 0.13 : 0);
    };
    return { scale: pose.scale, x: axis(pose.x, source.w, source.imageW, area.w),
      y: axis(pose.y, source.h, source.imageH, area.h) };
  }
  const centre = (source.w * ratio - area.w) / 2;
  const width = source.scale < source.fit ? area.w * pose.scale / source.fit : source.w * ratio;
  const across = pose.scale <= source.fit ? 0 : Math.max(0, width - area.w) / 2;
  return {
    scale: pose.scale,
    x: limit(pose.x, centre - across, centre + across, elastic ? area.w * 0.13 : 0),
    y: limit(pose.y, 0, Math.max(0, source.h * ratio - area.h), elastic ? area.h * 0.13 : 0),
  };
}

// The shell uses the cell for hit testing, and the fractional point for
// the transform. Reconstruct totals, not deltas from the last touch event.
export function report(area, from, to, start) {
  const at = [area.x + start.x, area.y + start.y];
  const still = transform(from, start, start, to.scale);
  return { x: Math.floor(at[0]), y: Math.floor(at[1]), at, scale: to.scale / from.scale,
    columns: still.x - to.x, rows: still.y - to.y };
}

// rowIn finds a row of the layout from in the layout to. Between two pages
// it stays as far from the closest one.
export function rowIn(to, from, row) {
  let page = null, near = Infinity;
  for (const p of from.pages || []) {
    const away = Math.max(p.y - row, row - p.y - p.h, 0);
    if (away < near) { page = p; near = away; }
  }
  const other = page && to.pages?.find(p => p.page === page.page);
  if (!other) return row * to.h / from.h;
  const inside = Math.max(0, Math.min(page.h, row - page.y));
  return other.y + inside * other.h / page.h + (row - page.y - inside);
}

const same = (a, b) => Math.abs(a.x - b.x) < 1e-8 && Math.abs(a.y - b.y) < 1e-8 && a.scale === b.scale;
const between = (a, b, t) => a + (b - a) * t;

export class Plane {
  constructor(view) {
    this.view = view;
    this.canvas = document.createElement('canvas');
    this.canvas.hidden = true;
    this.canvas.className = 'plane';
    this.canvas.setAttribute('aria-hidden', 'true');
    Object.assign(this.canvas.style, { position: 'absolute', pointerEvents: 'none' });
    view.wrapper.append(this.canvas);
    this.ctx = this.canvas.getContext('2d');
    this.retired = new Set();
    this.serial = 0;
    this.lastLook = -Infinity;
    this.tick = this.tick.bind(this);
  }

  get active() { return !!this.source; }
  get tracking() { return !!this.segment; }

  // Check a press against the physical clip, not a strip's shifted cells.
  at(x, y) {
    const { term, touchState } = this.view;
    if (!touchState.areas?.some(a => a.plane)) return null;
    const rect = term.renderer.getCanvas().getBoundingClientRect();
    const cell = this.view.metrics();
    const col = (x - rect.left) / cell.width, row = (y - rect.top) / cell.height;
    const inside = a => col >= a.x && col < a.x + a.w && row >= a.y && row < a.y + a.h;
    return touchState.areas.find(a => a.plane && inside(a) && !a.plane.fixed?.some(inside)) || null;
  }

  // The cover can get shorter when the horizontal scrollbar appears.
  layout(area) {
    const { wrapper, term } = this.view;
    const rect = term.renderer.getCanvas().getBoundingClientRect();
    const outer = wrapper.getBoundingClientRect();
    const { width, height } = this.view.metrics();
    this.cw = term.renderer.getCanvas().width / term.cols;
    this.ch = term.renderer.getCanvas().height / term.rows;
    this.left = rect.left + area.x * width;
    this.top = rect.top + area.y * height;
    this.cell = { width, height };
    Object.assign(this.canvas.style, { left: `${this.left - outer.left}px`, top: `${this.top - outer.top}px`,
      width: `${area.w * width}px`, height: `${area.h * height}px` });
    this.canvas.width = Math.round(area.w * this.cw);
    this.canvas.height = Math.round(area.h * this.ch);
  }

  point(touches) {
    const [a, b = a] = touches;
    return { x: ((a.clientX + b.clientX) / 2 - this.left) / this.cell.width,
      y: ((a.clientY + b.clientY) / 2 - this.top) / this.cell.height,
      size: Math.max(1, Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY)) };
  }

  // Retain the old layout until the last frame using it. ImageLayer can
  // delete or replace its entries as soon as the shell changes scale.
  decoded(id, bitmap) {
    if (!this.active) return;
    if (this.area.plane.id === this.source.id) {
      for (const tile of this.back) if (tile.id === id && !tile.bitmap) tile.bitmap = bitmap;
    }
    this.wake();
  }

  retire(bitmap) {
    if (!bitmap) return;
    if (this.active && this.back.some(t => t.bitmap === bitmap)) this.retired.add(bitmap);
    else bitmap.close();
  }

  // Most gestures borrow tiles directly. When a layout is incomplete, keep
  // the pixels already visible as a fallback for the missing pieces. A
  // chained gesture needs at most one such copy, not a stack of canvases.
  snapshot(previous) {
    const canvas = document.createElement('canvas');
    canvas.width = this.canvas.width;
    canvas.height = this.canvas.height;
    const ctx = canvas.getContext('2d');
    const { area, cw, ch } = this;
    if (previous) ctx.drawImage(this.canvas, 0, 0);
    else {
      const x = -area.x * cw, y = -area.y * ch;
      ctx.drawImage(this.view.term.renderer.getCanvas(), x, y);
      ctx.drawImage(this.view.images.canvas, x, y);
      this.holes(ctx);
    }
    this.under = { canvas, pose: this.pose };
  }

  open(area) {
    if (this.active && area.plane.owner !== this.source.owner) this.reset();
    if (this.active) {
      if (this.front && !this.canvas.hidden) this.snapshot(true);
      return;
    }
    this.area = area;
    this.layout(area);
    const p = this.source = area.plane;
    this.serial = Math.max(this.serial, p.serial || 0);
    this.back = (p.tiles || []).map(t => ({ ...t, bitmap: this.bitmap(t) }));
    const strip = this.view.scroller.takePlane(area);
    this.sent = { scale: p.scale, x: p.x, y: strip?.target ?? p.y };
    this.pose = { ...this.sent, y: strip?.shown ?? p.y };
    const sharp = this.back.filter(t => !t.soft);
    if (!p.ready || !sharp.length || sharp.some(t => !t.bitmap)) this.snapshot(false);
    this.view.placeGrips();
  }

  // The gesture may start on a picture we have just sent, before its
  // sharper replacement reaches us. Keep the local pose as the new start.
  begin(area, touches, time) {
    this.forgetTap();
    this.open(area);
    this.animation = null;
    this.focus = this.anchor = this.point(touches);
    this.fade = null;
    this.zoom = touches.length >= 2 || this.pose.scale !== this.sent.scale;
    this.rebase(touches, time);
    this.wake();
  }

  rebase(touches, time) {
    const start = this.point(touches);
    const pinch = touches.length >= 2;
    if (pinch && !this.zoom && start.x >= 0 && start.x < this.area.w && start.y >= 0 && start.y < this.area.h) {
      this.focus = this.anchor = start;
    }
    this.zoom ||= pinch;
    this.segment = { start, pose: this.pose, pinch, time, last: start, vx: 0, vy: 0 };
  }

  move(touches, time) {
    const s = this.segment;
    if (!s || !touches.length) return;
    const point = this.point(touches);
    const dt = time - s.time;
    if (dt > 0) {
      const mix = Math.min(1, dt / 45);
      s.vx = between(s.vx, (point.x - s.last.x) / dt, mix);
      s.vy = between(s.vy, (point.y - s.last.y) / dt, mix);
    }
    s.time = time;
    s.last = point;
    if (s.pinch) this.focus = point;
    const { min, max } = this.source;
    const scale = s.pinch ? limit(s.pose.scale * point.size / s.start.size, min, max, s.pose.scale * 0.16) : s.pose.scale;
    this.pose = bounded(this.source, this.area, transform(s.pose, s.start, point, scale), true);
    this.wake();
  }

  lift(touches, time) {
    if (touches.length && !(this.source.free && touches.length === 1)) return this.rebase(touches, time);
    const s = this.segment;
    this.segment = null;
    const speed = Math.hypot(s.vx, s.vy);
    if (!this.source.free && !s.pinch && time - s.time < 50 && speed > 0.012 && same(this.pose, this.clamped())) {
      const duration = GLIDE + GLIDE_MORE * Math.min(speed, 0.35);
      const travel = duration / CURVE * Math.min(1, 0.35 / speed);
      const goal = bounded(this.source, this.area, {
        scale: this.pose.scale, x: this.pose.x - s.vx * travel, y: this.pose.y - s.vy * travel,
      }, false);
      // A near edge shortens the throw. A stationary picture must not
      // swallow taps for the remainder of an invisible animation.
      const distance = Math.hypot(goal.x - this.pose.x, goal.y - this.pose.y);
      if (distance < 0.005) return this.commit();
      this.animate('throw', goal, Math.min(duration, CURVE * distance / Math.min(speed, 0.35)));
    } else this.settle();
  }

  clamped() {
    const { min, max, fit } = this.source;
    let scale = limit(this.pose.scale, min, max);
    if (this.zoom && !this.source.free && Math.abs(scale / fit - 1) <= 0.04) scale = fit;
    const focus = this.focus;
    return bounded(this.source, this.area, transform(this.pose, focus, focus, scale), false);
  }

  settle() {
    const target = this.clamped();
    if (same(this.pose, target)) this.commit();
    else this.animate('settle', target, SETTLE);
  }

  // Catch a throw without clicking through it. A handoff already has a
  // commit, so interruption there never sends a second one.
  halt() {
    if (!this.animation || this.animation.kind === 'align') return false;
    this.animation = null;
    this.pose = this.clamped();
    this.commit();
    return true;
  }

  animate(kind, to, duration) {
    this.animation = { kind, from: this.pose, to, duration, start: performance.now() };
    this.wake();
  }

  forgetTap() {
    clearTimeout(this.tapTimer);
    this.firstTap = null;
  }

  tap(area, x, y, click) {
    const first = this.firstTap;
    this.forgetTap();
    if (first && first.owner === area.plane.owner && Math.hypot(first.x - x, first.y - y) < 24) {
      this.open(area);
      this.focus = this.anchor = this.point([{ clientX: x, clientY: y }]);
      this.zoom = true;
      const { fit, min, max, actual = 0 } = this.source;
      const scale = this.pose.scale > fit * 1.04 ? fit : limit(Math.max(actual, fit * DOUBLE_ZOOM), min, max);
      const to = transform(this.pose, this.anchor, this.anchor, scale);
      this.animate('double', bounded(this.source, this.area, to, false), 200);
      return;
    }
    if (first) first.click();
    this.firstTap = { owner: area.plane.owner, x, y, click };
    this.tapTimer = setTimeout(() => {
      this.firstTap = null;
      if (this.at(x, y)?.plane.owner === area.plane.owner) click();
    }, DOUBLE);
  }

  send(name, fields) {
    this.view.host.viewerEvent('gesture', JSON.stringify({ name, ...fields }));
  }

  commit() {
    const name = this.zoom ? 'zoom' : 'pan';
    const fields = report(this.area, this.sent, this.pose, this.anchor);
    if (!this.zoom) delete fields.scale;
    this.waitFor = ++this.serial;
    this.send(name, { ...fields, serial: this.serial });
    this.send(name + '-end');
    this.sent = this.pose;
    this.wake();
  }

  // Register at the anchor. Page margins are centred, and the gaps between
  // pages do not grow with scale, so the page under the anchor tells the row.
  registered(p) {
    if (p.free) return transform(this.sent, this.anchor, this.anchor, p.scale);
    const ratio = p.scale / this.source.scale;
    return { scale: p.scale, x: p.x + (this.source.w * ratio - p.w) / 2,
      y: p.actual ? p.y + (this.source.h * ratio - p.h) / 2 :
        rowIn(this.source, p, p.y + this.anchor.y) * ratio - this.anchor.y };
  }

  update(areas) {
    const owner = this.source?.owner ?? this.firstTap?.owner;
    if (!owner) return;
    const area = areas?.find(a => a.plane?.owner === owner);
    if (!area) return this.reset();
    if (!this.active) return;
    const p = area.plane;
    if ((p.serial || 0) < (this.area.plane.serial || 0)) return;
    if (area.w !== this.area.w || area.h !== this.area.h || area.x !== this.area.x || area.y !== this.area.y) this.layout(area);
    this.area = area;
    if (p.actual && this.tracking && p.id !== this.source.id) {
      // A prepared picture can sharpen the current gesture without changing
      // the local position or acknowledging the eventual commit.
      this.frontAt = this.registered(p);
      this.front = p;
    } else if (this.waitFor && p.serial >= this.waitFor && !this.tracking && (!this.animation || this.animation.kind === 'align')) {
      const to = this.registered(p);
      if (!this.front || this.front.id !== p.id || !same(this.sent, to)) {
        this.sent = to;
        if (!same(this.pose, to)) this.animate('align', to, SETTLE);
      }
      this.frontAt = to;
      this.front = p;
    }
    this.wake();
  }

  bitmap(tile) { return this.view.images.images.get(tile.id)?.bitmap; }

  holes(ctx) {
    const { area } = this;
    for (const b of area.plane.fixed || []) {
      ctx.clearRect((b.x - area.x) * this.cw, (b.y - area.y) * this.ch, b.w * this.cw, b.h * this.ch);
    }
  }

  // Round the two edges, not the width, so abutting tiles never have a seam.
  draw(tiles, scale, dx, dy, soft = false) {
    let complete = true, visible = false;
    for (const tile of tiles || []) {
      if (!!tile.soft !== soft) continue;
      const l = Math.round((tile.x * scale + dx) * this.cw);
      const t = Math.round((tile.y * scale + dy) * this.ch);
      const r = Math.round(((tile.x + tile.w) * scale + dx) * this.cw);
      const b = Math.round(((tile.y + tile.h) * scale + dy) * this.ch);
      if (r <= 0 || b <= 0 || l >= this.canvas.width || t >= this.canvas.height) continue;
      visible = true;
      const bitmap = tile.bitmap || this.bitmap(tile);
      if (!bitmap) { complete = false; continue; }
      this.ctx.drawImage(bitmap, l, t, r - l, b - t);
    }
    return complete && visible;
  }

  wake() {
    if (this.active) this.turn ||= requestAnimationFrame(this.tick);
  }

  advance(now) {
    const a = this.animation;
    if (a) {
      const t = limit((now - a.start) / a.duration, 0, 1);
      const f = a.kind === 'throw' ? 1 - (1 - t) ** CURVE : t * t * (3 - 2 * t);
      const to = a.to, from = a.from;
      this.pose = { scale: between(from.scale, to.scale, f), x: between(from.x, to.x, f), y: between(from.y, to.y, f) };
      if (t >= 1) {
        this.animation = null;
        if (a.kind !== 'align') this.commit();
      }
    }
    const clock = performance.now();
    if ((this.tracking || this.animation?.kind === 'throw') && clock - this.lastLook >= LOOK) {
      this.lastLook = clock;
      this.send('look', report(this.area, this.sent, this.pose, this.anchor));
    }
  }

  // Draw the target at the same document point as the source, until the
  // old picture is no longer needed underneath it.
  paint(now) {
    const { pose, source, area, front, ctx, canvas, under } = this;
    ctx.fillStyle = area.plane.ground;
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    // A throw can go past every sharp tile. Small pictures of the pages lie
    // below all the others, whichever layout they came with.
    this.draw(this.back, pose.scale / source.scale, -pose.x, -pose.y, true);
    const latest = front || (area.plane.id === source.id && area.plane !== source ? area.plane : null);
    if (latest) {
      const ratio = pose.scale / latest.scale, at = front ? this.frontAt : latest;
      this.draw(latest.tiles, ratio, (at.x - latest.x) * ratio - pose.x, (at.y - latest.y) * ratio - pose.y, true);
    }
    this.draw(this.back, pose.scale / source.scale, -pose.x, -pose.y);
    if (under) {
      const ratio = pose.scale / under.pose.scale;
      ctx.drawImage(under.canvas, (under.pose.x * ratio - pose.x) * this.cw, (under.pose.y * ratio - pose.y) * this.ch,
        under.canvas.width * ratio, under.canvas.height * ratio);
    }
    // Look requests can add neighbours to the initial layout. Avoid drawing
    // it twice in the common case of one unchanged tile list.
    if (!front && area.plane.id === source.id && (area.plane !== source || under)) {
      this.draw(area.plane.tiles, pose.scale / source.scale, -pose.x, -pose.y);
    }
    let ready = false;
    if (front) {
      const ratio = pose.scale / front.scale;
      const fade = front.free && front.ready && !this.tracking && front.serial >= this.waitFor &&
        front.tiles?.length && front.tiles.every(tile => this.bitmap(tile));
      if (fade) {
        this.fade ??= now;
        ctx.globalAlpha = Math.min(1, (now - this.fade) / FADE);
        if (ctx.globalAlpha < 1) this.wake();
      }
      const complete = (!front.free || fade) && this.draw(front.tiles, ratio,
        (this.frontAt.x - front.x) * ratio - pose.x, (this.frontAt.y - front.y) * ratio - pose.y);
      const opaque = ctx.globalAlpha === 1;
      ctx.globalAlpha = 1;
      ready = opaque && complete && front.ready && front.serial >= this.waitFor && !this.tracking && !this.animation;
    }
    this.holes(ctx);
    canvas.hidden = false;
    return ready;
  }

  tick(now) {
    this.turn = 0;
    if (!this.active) return;
    this.advance(now);
    const ready = this.paint(now);
    // One complete paint separates decoding the last bitmap from exposing
    // the terminal. The image layer has its own frame callback.
    if (ready && this.painted === this.front) return this.reset();
    this.painted = ready ? this.front : null;
    if (ready || this.animation) this.wake();
    this.view.bars?.update();
  }

  cancel() {
    this.forgetTap();
    if (!this.tracking) return;
    this.segment = null;
    if (!this.waitFor) this.reset();
    else {
      this.pose = this.sent;
      this.update(this.view.touchState.areas);
    }
  }

  reset() {
    this.forgetTap();
    cancelAnimationFrame(this.turn);
    this.turn = 0;
    this.source = this.back = this.segment = this.animation = null;
    this.area = this.front = this.under = this.painted = null;
    this.waitFor = 0;
    this.fade = null;
    this.canvas.hidden = true;
    for (const bitmap of this.retired) bitmap.close();
    this.retired.clear();
    this.view.placeGrips();
    this.view.bars?.update();
  }
}
