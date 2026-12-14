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
