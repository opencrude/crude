// Large files of this Crude build: the shell for this device and the
// renderers. A file arrives compressed in parts that stay on the device, so a
// connection that drops continues where it stopped, also after the page was
// closed. A finished file is checked against the build's own digest, and a
// new build replaces the files of the old one.
//
// A program that starts often is kept decoded, as one response of the cache.
// The browser then keeps its compiled code with that response, and the next
// start takes a third of the time. It cannot do that for a response that the
// page puts together.
'use strict';

(() => {
  const PART = 256 << 10;
  const STALL = 15000; // ms without a byte before the request starts again
  const CACHE = 'crude-files';
  let listing = null;
  const running = new Map();

  const pause = (ms) => new Promise((resolve) => {
    const timer = setTimeout(done, ms);
    function done() {
      clearTimeout(timer);
      globalThis.removeEventListener?.('online', done);
      resolve();
    }
    globalThis.addEventListener?.('online', done);
  });

  // files lists the large files of the build that serves this page.
  function files() {
    listing ??= (async () => {
      const response = await fetch('files.json', { cache: 'no-cache' });
      if (!response.ok) throw new Error(`files.json: ${response.status}`);
      return response.json();
    })().catch((error) => { listing = null; throw error; });
    return listing;
  }

  async function openCache() {
    try {
      return await caches.open(CACHE);
    } catch {
      return null; // private browsing: the parts stay in memory only
    }
  }

  const partURL = (name, tag, index) => new URL(`${name}.gz?v=${tag}&part=${index}`, location.href).href;

  const wholeURL = (name, tag) => new URL(`${name}?v=${tag}&whole`, location.href).href;

  // clean removes the parts of other builds.
  async function clean(cache, list) {
    const tags = new Set(Object.values(list).map((file) => file.tag));
    for (const request of await cache.keys()) {
      if (!tags.has(new URL(request.url).searchParams.get('v'))) await cache.delete(request);
    }
  }

  async function digest(parts) {
    const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', await new Blob(parts).arrayBuffer()));
    return Array.from(sum.subarray(0, 12), (byte) => byte.toString(16).padStart(2, '0')).join('');
  }

  // request reads the file from byte offset and gives each chunk to take.
  async function request(name, tag, offset, take) {
    const abort = new AbortController();
    let timer = setTimeout(() => abort.abort(), STALL);
    try {
      const response = await fetch(`${name}.gz?v=${tag}`, { headers: offset ? { Range: `bytes=${offset}-` } : {}, signal: abort.signal, cache: 'no-store' });
      if (response.status === 404) throw Object.assign(new Error('Crude was updated. Reload the page.'), { final: true });
      if (offset ? response.status !== 206 : !response.ok) throw new Error(`${name}: ${response.status}`);
      const reader = response.body.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        clearTimeout(timer);
        if (done) return;
        timer = setTimeout(() => abort.abort(), STALL);
        await take(value);
      }
    } finally {
      clearTimeout(timer);
      abort.abort();
    }
  }

  async function fetchParts(name, progress, once) {
    const list = await files();
    const file = list[name];
    if (!file) throw new Error(`this build has no ${name}`);
    const cache = await openCache();
    if (cache) await clean(cache, list).catch(() => {});
    const count = Math.ceil(file.size / PART);
    const parts = [];
    while (cache && parts.length < count) {
      const kept = await cache.match(partURL(name, file.tag, parts.length));
      if (!kept) break;
      parts.push(await kept.arrayBuffer());
    }
    let have = parts.reduce((sum, part) => sum + part.byteLength, 0);
    let pending = [];
    let held = 0;
    progress(have, file.size);
    const store = async (last) => {
      while (held >= PART || last && held) {
        const all = new Uint8Array(await new Blob(pending).arrayBuffer());
        const part = all.slice(0, PART);
        pending = all.length > PART ? [all.subarray(PART)] : [];
        held = all.length - part.length;
        if (cache) await cache.put(partURL(name, file.tag, parts.length), new Response(part)).catch(() => {});
        parts.push(part.buffer);
      }
    };
    for (let failures = 0; have < file.size;) {
      const before = have;
      try {
        await request(name, file.tag, have, async (chunk) => {
          pending.push(chunk);
          held += chunk.length;
          have += chunk.length;
          progress(have, file.size);
          await store(false);
        });
      } catch (error) {
        if (error.final || once && have === before) throw error;
      }
      if (have > before) failures = 0;
      else await pause(Math.min(20000, 500 * 2 ** failures++));
    }
    await store(true);
    if (await digest(parts) !== file.tag) {
      if (cache) for (let i = 0; i < parts.length; i++) await cache.delete(partURL(name, file.tag, i));
      throw new Error(`${name} arrived damaged. Try again.`);
    }
    return { parts, type: file.type };
  }

  // load returns the file as a decoded response. It keeps trying over a bad
  // connection; with once, it fails when no byte arrives.
  async function load(name, { progress = () => {}, once = false, whole = false } = {}) {
    const kept = whole && await openCache();
    if (kept) {
      const file = (await files())[name];
      const found = file && await kept.match(wholeURL(name, file.tag));
      if (found) {
        progress(file.size, file.size);
        return found;
      }
    }
    let job = running.get(name);
    if (!job) {
      job = { listeners: new Set(), last: null };
      job.done = fetchParts(name, (have, size) => {
        job.last = [have, size];
        for (const listener of job.listeners) listener(have, size);
      }, once).finally(() => running.delete(name));
      running.set(name, job);
    }
    job.listeners.add(progress);
    if (job.last) progress(...job.last);
    const { parts, type } = await job.done;
    const decoded = () => new Response(new Blob(parts).stream().pipeThrough(new DecompressionStream('gzip')), { headers: { 'Content-Type': type } });
    if (!kept) return decoded();
    const { tag } = (await files())[name];
    try {
      await kept.put(wholeURL(name, tag), decoded());
      const found = await kept.match(wholeURL(name, tag));
      if (!found) return decoded();
      for (let i = 0; i < parts.length; i++) await kept.delete(partURL(name, tag, i));
      return found;
    } catch (error) {
      console.warn(`crude: ${name} is not kept decoded`, error); // no room: the parts stay
      return decoded();
    }
  }

  // ready reports whether the whole file is on this device.
  async function ready(name) {
    try {
      const file = (await files())[name];
      const cache = file && await openCache();
      if (cache && await cache.match(wholeURL(name, file.tag))) return true;
      return !!cache && !!await cache.match(partURL(name, file.tag, Math.ceil(file.size / PART) - 1));
    } catch {
      return false;
    }
  }

  globalThis.crudeDownloads = { files, load, ready };
})();
