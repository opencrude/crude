// Addresses that the page reads and builds. Kept apart from crude.js, which
// needs a document, so that a test can run them as they are.

// pairingFingerprint reads the core fingerprint from a pairing link,
// <address>/#pair=<fingerprint>. A fingerprint is 32 base32 characters,
// written in lower case by core/remotelink; a typed link may change the case.
export function pairingFingerprint(hash) {
  const match = /(?:^#|&)pair=([a-z2-7]{32})(?:&|$)/i.exec(hash || '');
  return match ? match[1].toLowerCase() : '';
}

// socketURL is the WebSocket address of a path next to the page, so a page
// served below a proxy prefix reaches its own core.
export function socketURL(path, pageHref) {
  const url = new URL(path, pageHref);
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  url.search = '';
  url.hash = '';
  return url.href;
}
