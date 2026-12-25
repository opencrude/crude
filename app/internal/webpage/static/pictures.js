// A Kitty image can occupy thousands of terminal cells. Decode its position
// from the cells, but clip and draw each rectangular piece just once.
export const PLACEHOLDER = 0x10eeee;

function pictureLine(term, cells, marks, y) {
  const { cols, wasmTerm } = term;
  const cover = term.renderer?.cover;
  // Do not skip a partial run: the next visible cell can inherit its
  // position from the cell on its left. A hole exposes the row too.
  const area = cover?.area;
  const skip = area && y >= area.top && y < area.bottom &&
    (area.right === cols || cells[y * cols + area.right]?.codepoint !== PLACEHOLDER) &&
    !cover.holes.some(b => y >= b.top && y < b.bottom);
  const result = [];
  let run = null;
  for (let x = 0; x < cols; x++) {
    if (skip && x === area.left) {
      x = area.right - 1;
      run = null;
      continue;
    }
    const cell = cells[y * cols + x];
    if (cell?.codepoint !== PLACEHOLDER) {
      run = null;
      continue;
    }
    const glyph = wasmTerm.getGrapheme(y, x, true) || [];
    const low = cell.fg_r << 16 | cell.fg_g << 8 | cell.fg_b;
    // A bare Kitty continuation inherits the high byte too. At the right
    // margin Ghostty can attach the final marks to the previous cell.
    const high = glyph.length < 2 && run && (run.id & 0xffffff) === low ? run.id >>> 24 : marks.get(glyph[3]) || 0;
    const id = (high << 24 | low) >>> 0;
    const bg = cell.bg_r << 16 | cell.bg_g << 8 | cell.bg_b;
    const row = marks.get(glyph[1]) ?? (run?.id === id ? run.row : 0);
    const col = marks.get(glyph[2]) ?? (run?.id === id && run.row === row ? run.col + run.w : 0);
    if (run && run.id === id && run.row === row && run.col + run.w === col && run.bg === bg) {
      run.w++;
    } else {
      run = { id, bg, row, col, x, y, w: 1, h: 1 };
      result.push(run);
    }
  }
  return result;
}

// Keep immutable horizontal runs for clean rows. Only the merged blocks
// change height or hold a reference to the current bitmap and placement.
function blocks(term, cells, marks, lines, dirty) {
  const result = [];
  const above = [];
  for (let y = 0; y < term.rows; y++) {
    if (!lines[y] || !dirty || dirty.has(y)) lines[y] = pictureLine(term, cells, marks, y);
    for (const part of lines[y]) {
      const prev = above[part.x];
      if (prev && prev.y + prev.h === y && prev.row + prev.h === part.row && prev.w === part.w &&
        prev.col === part.col && prev.id === part.id && prev.bg === part.bg) {
        prev.h++;
      } else {
        above[part.x] = { ...part };
        result.push(above[part.x]);
      }
    }
  }
  return result;
}

// Paint the picture at its full placement scale, even when only a piece is
// visible. The same image can have several disjoint pieces around controls.
function draw(ctx, part, image, cw, ch) {
  const { x, y, w, h, row, col, bg, bitmap, placement } = part;
  const dx = x * cw, dy = y * ch;
  ctx.fillStyle = `rgb(${bg >> 16},${bg >> 8 & 255},${bg & 255})`;
  ctx.fillRect(dx, dy, w * cw, h * ch);
  if (!bitmap || !placement) return;
  const sx = placement.x || 0, sy = placement.y || 0;
  const sw = placement.width || image.width - sx, sh = placement.height || image.height - sy;
  const cols = placement.cols || Math.ceil(sw / cw), rows = placement.rows || Math.ceil(sh / ch);
  if (col >= cols || row >= rows || sw <= 0 || sh <= 0) return;
  const boxW = cols * cw, boxH = rows * ch;
  const scale = Math.min(boxW / sw, boxH / sh);
  const drawW = sw * scale, drawH = sh * scale;
  const originX = dx - col * cw + (boxW - drawW) / 2;
  const originY = dy - row * ch + (boxH - drawH) / 2;
  ctx.save();
  ctx.beginPath();
  ctx.rect(dx, dy, Math.min(w, cols - col) * cw, Math.min(h, rows - row) * ch);
  ctx.clip();
  const kx = bitmap.width ? bitmap.width / image.width : 1, ky = bitmap.height ? bitmap.height / image.height : 1;
  ctx.drawImage(bitmap, sx * kx, sy * ky, sw * kx, sh * ky, originX, originY, drawW, drawH);
  ctx.restore();
}

// Resolve at paint time. A row can stay in the strip longer than the
// bitmap or its placement. The row does not own either one.
function resolve(layer, part) {
  const choices = layer.placements.get(part.id);
  part.placement = choices && (choices.get(0) || choices.values().next().value);
  part.bitmap = layer.images.get(part.id)?.bitmap;
}

// A whole row of pictures has no visible text. Read it with Ghostty, but
// skip the text canvas that every picture would paint over. A mixed row
// still uses the normal renderer, including text from its neighbours.
export class PictureRows {
  constructor(view, marks) { this.view = view; this.marks = marks; }

  read(cols, text) {
    const { term } = this.view;
    if (!text.includes(String.fromCodePoint(PLACEHOLDER))) return null;
    this.parser ??= term.ghostty.createTerminal(cols, 1, { ...term.buildWasmConfig(), scrollbackLimit: 0 });
    const parser = this.parser;
    if (parser.cols !== cols) parser.resize(cols, 1);
    parser.write('\x1b[0m\x1b[2J\x1b[H' + text);
    parser.update();
    const cells = parser.getViewport();
    if (!cells.every(cell => cell.codepoint === PLACEHOLDER)) return null;
    return pictureLine({ cols, wasmTerm: parser }, cells, this.marks, 0);
  }

  // paint draws a row. old is what the row showed before, if anything. Where a
  // picture is still being decoded, or was taken back, that stays. It returns
  // whether every part shows a picture now.
  paint(ctx, parts, left, top, cw, ch, old) {
    const { images } = this.view;
    let whole = true;
    ctx.save();
    ctx.translate(left, top);
    for (const part of parts) {
      resolve(images, part);
      const there = part.bitmap && part.placement;
      if (!there) whole &&= !!old?.whole;
      if (there || !old) draw(ctx, part, images.images.get(part.id), cw, ch);
    }
    ctx.restore();
    return whole;
  }

  clear() {
    this.parser?.free();
    this.parser = null;
  }
}

// Clear the transparent icon layer except for pictures that have not
// changed. A decoded bitmap or a placement can change without a new cell. A
// picture that is still being decoded leaves the one before it on the screen.
export function paintPictures(layer, cells, cw, ch, marks, dirty) {
  const { ctx, canvas, images, view: { term } } = layer;
  const { width, height } = canvas;
  const last = layer.pictures;
  const reuse = last && last.width === width && last.height === height && last.cw === cw && last.ch === ch;
  const cover = term.renderer?.cover;
  const lines = reuse && last.cover === cover && last.buffer === term.wasmTerm ? last.lines : [];
  const parts = blocks(term, cells, marks, lines, dirty);
  const positions = new Map();
  const fresh = [];
  const kept = [];
  let split = false;
  for (const part of parts) {
    resolve(layer, part);
    const key = part.y * term.cols + part.x;
    const old = reuse && last.positions.get(key);
    const sameBox = old && old.w === part.w && old.h === part.h;
    const waits = reuse && last.positions.size && !(part.bitmap && part.placement);
    positions.set(key, part);
    if (waits && !sameBox) split = true;
    if (waits || sameBox && old.row === part.row && old.col === part.col && old.id === part.id &&
      old.bg === part.bg && old.bitmap === part.bitmap && old.placement === part.placement) {
      kept.push(part);
    } else fresh.push(part);
  }
  // The terminal can replace a picture a few rows at a time. When the
  // rectangles split or rejoin, keep the intersection of old pictures and
  // waiting cells, never icons or text that used to be beside a picture.
  if (split) clearOutside(ctx, width, height, cw, ch, last.positions.values());
  if (kept.length) clearOutside(ctx, width, height, cw, ch, kept);
  else ctx.clearRect(0, 0, width, height);
  for (const part of fresh) draw(ctx, part, images.get(part.id), cw, ch);
  layer.pictures = { positions, width, height, cw, ch, lines, cover, buffer: term.wasmTerm };
}

function clearOutside(ctx, width, height, cw, ch, parts) {
  ctx.save();
  ctx.beginPath();
  ctx.rect(0, 0, width, height);
  for (const part of parts) ctx.rect(part.x * cw, part.y * ch, part.w * cw, part.h * ch);
  ctx.clip('evenodd');
  ctx.clearRect(0, 0, width, height);
  ctx.restore();
}
