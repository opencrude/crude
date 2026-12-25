// The scroll position of every part that a finger scrolls. Crude counts whole
// rows and is asked for the end of a flick early, so only the page knows what
// it shows now: it draws the thumb from there, by pixels and in the same frame.

import { scrollArea } from './scroll.js';

const SETTLE = 110; // ms: how fast the thumb takes a new length of the content
const SHORTEST = 28; // CSS pixels
const WIDTH = 3;
const INSET = 2;

// thumb is where a thumb stands on a track, in the unit of the track.
export function thumb({ row, content, view }, track, shortest = 0) {
  const size = Math.min(track, Math.max(shortest, track * view / Math.max(view, content)));
  const way = Math.max(0, content - view);
  return { size, top: way ? (track - size) * Math.min(1, Math.max(0, row / way)) : 0 };
}

export class ScrollBars {
  constructor(view) {
    this.view = view;
    this.box = document.createElement('div');
    this.box.className = 'bars';
    view.wrapper.append(this.box);
    this.bars = [];
    this.last = 0;
    this.tick = this.tick.bind(this);
  }

  // position reads what is on the screen, not what Crude is asked for. source
  // changes with the measure of the content: older messages came in, or a part
  // of a chat got its real height.
  position(s) {
    const { scroller, plane } = this.view;
    const middle = { col: s.x + Math.ceil(s.w / 2), row: s.y + Math.ceil(s.h / 2) };
    if (plane?.active && scrollArea([{ ...plane.area, above: 0, below: 0 }], middle)) {
      const { pose, source, area } = plane;
      return { row: pose.y, content: source.h * pose.scale / source.scale, view: area.h, source: 'plane' };
    }
    const { buffer, motion } = scroller;
    if (buffer && scrollArea([buffer.frame], middle)) {
      const { content, h } = buffer.frame;
      return { row: buffer.base + (motion?.absolute ? motion.shown : buffer.at), content, view: h, source: `${buffer.frame.id} ${buffer.base} ${content}` };
    }
    const moving = motion && !motion.absolute && scroller.known && scroller.known.top === s.y && scroller.known.left === s.x;
    return { row: s.offset + (moving ? motion.shown - motion.at : 0), content: s.content, view: s.h, source: `rows ${s.content}` };
  }

  update() {
    const { scrolls = [], thumb: color } = this.view.touchState;
    const shown = scrolls.filter((s) => s.content > s.h && s.bar !== undefined);
    while (this.bars.length > shown.length) this.bars.pop().element.remove();
    if (!shown.length) return;
    const { width, height } = this.view.metrics();
    shown.forEach((s, i) => {
      let bar = this.bars[i];
      if (!bar) {
        bar = this.bars[i] = { element: document.createElement('div'), offTop: 0, offSize: 0 };
        this.box.append(bar.element);
      }
      const at = this.position(s);
      const now = thumb(at, s.h * height - 2 * INSET, SHORTEST);
      const place = `${s.x} ${s.y} ${s.w} ${s.h} ${s.bar} ${width} ${height}`;
      if (bar.place !== place) {
        bar.place = place;
        bar.offTop = bar.offSize = 0;
        const canvas = this.view.term.renderer.getCanvas().getBoundingClientRect();
        const wrapper = this.view.wrapper.getBoundingClientRect();
        bar.element.style.left = `${canvas.left - wrapper.left + (s.bar + 1) * width - WIDTH - 1}px`;
        bar.element.style.top = `${canvas.top - wrapper.top + s.y * height + INSET}px`;
      } else if (bar.source !== at.source && bar.now) {
        // The same content, measured in another way: go there, do not jump.
        bar.offTop += bar.now.top - now.top;
        bar.offSize += bar.now.size - now.size;
      }
      bar.source = at.source;
      bar.now = now;
      bar.track = s.h * height - 2 * INSET;
      bar.element.style.background = color;
      this.draw(bar);
    });
    this.settle();
  }

  // resize reads the places again after the grid changed.
  resize() {
    for (const bar of this.bars) bar.place = '';
    this.update();
  }

  draw(bar) {
    const ratio = window.devicePixelRatio || 1;
    const size = Math.min(bar.track, Math.max(SHORTEST, bar.now.size + bar.offSize));
    const top = Math.max(0, Math.min(bar.track - size, bar.now.top + bar.offTop));
    const style = `${Math.round(size * ratio) / ratio}px`;
    if (bar.element.style.height !== style) bar.element.style.height = style;
    bar.element.style.transform = `translate3d(0, ${Math.round(top * ratio) / ratio}px, 0)`;
  }

  settle() {
    if (this.turn || !this.bars.some((bar) => bar.offTop || bar.offSize)) return;
    this.last = performance.now();
    this.turn = requestAnimationFrame(this.tick);
  }

  tick(now) {
    this.turn = 0;
    const rest = Math.exp(-Math.max(0, now - this.last) / SETTLE);
    for (const bar of this.bars) {
      for (const part of ['offTop', 'offSize']) {
        bar[part] *= rest;
        if (Math.abs(bar[part]) < 0.3) bar[part] = 0;
      }
      this.draw(bar);
    }
    this.last = now;
    if (this.bars.some((bar) => bar.offTop || bar.offSize)) this.turn = requestAnimationFrame(this.tick);
  }
}
