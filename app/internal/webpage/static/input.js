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
