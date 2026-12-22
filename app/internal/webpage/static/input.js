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
// a one-line header: keep a small tap inset above it even with the IME up.
export function fitGrid(rect, cell, ratio, touch) {
  const width = Math.round(rect.width * ratio), height = Math.round(rect.height * ratio);
  const cw = Math.max(1, Math.round(cell.width * ratio));
  const ch = Math.max(1, Math.round(cell.height * ratio));
  const inset = touch && height < 28 * ch ? Math.round(10 * ratio) : 0;
  const cols = Math.max(2, Math.floor(width / cw));
  const rows = Math.max(1, Math.floor((height - inset) / ch));
  // When short, the inset is part of the header's tap target (cellAt
  // clamps the gutter to the first row). Leave the rest under the dock.
  const top = touch ? Math.max(0, Math.min(height - rows * ch, inset || Math.floor((height - rows * ch) / 2))) / ratio : 0;
  return { cols, rows, top };
}

// The page can read only File objects in this user gesture. The shell can
// request the next window of the next item, not an arbitrary path. Keep each
// response well below the terminal link's input queue, even on a slow link.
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
