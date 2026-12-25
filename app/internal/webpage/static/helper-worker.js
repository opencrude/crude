// A helper of a Crude shell that runs in this browser. One helper runs one
// bundled renderer (SVG and math, Mermaid, Typst) or the Emmet expander, so a
// heavy drawing never holds the shell. The shell ends a helper that runs past
// its time (tui/imagepreview, text/emmet).
// It also decodes and encodes pictures, which the browser does faster than Go.
/* global importScripts, crudeDownloads, CrudeEmmet */
'use strict';

importScripts('downloads.js');

// WebAssembly tells JavaScript no types, so the calls that take or return
// more than 32-bit integers are here. A result of 64 bits is a BigInt.
const float = new DataView(new ArrayBuffer(4));
const asFloat = (bits) => { float.setUint32(0, Number(bits)); return float.getFloat32(0); };
const int = Number;
const types = {
  'svg.wasm math': [int, int, asFloat],
  'typst.wasm render': [(value) => BigInt.asIntN(64, value), int],
};

let compiled = null;
let stylesheetIndex = null;
const instances = new Map();
const files = new Map();

function compile(name) {
  compiled ??= crudeDownloads.load(name).then((response) => WebAssembly.compileStreaming(response))
    .catch((error) => { compiled = null; throw error; });
  return compiled;
}

function file(name) {
  if (!files.has(name)) {
    files.set(name, crudeDownloads.load(name).then((response) => response.arrayBuffer()).then((data) => new Uint8Array(data))
      .catch((error) => { files.delete(name); throw error; }));
  }
  return files.get(name);
}

const memory = (id) => new Uint8Array(instances.get(id).exports.memory.buffer);

// The pixels as they are in the file, as the desktop shell reads them: not
// turned, and in the colors of the file.
const RAW = { imageOrientation: 'none', premultiplyAlpha: 'none', colorSpaceConversion: 'none' };
const decode = (data) => createImageBitmap(new Blob([data]), RAW);

const work = {
  pictureSize: async (data) => {
    const bitmap = await decode(data);
    const size = [bitmap.width, bitmap.height];
    bitmap.close();
    return size;
  },
  picturePixels: async (data) => {
    const bitmap = await decode(data);
    const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext('2d', { willReadFrequently: true });
    ctx.drawImage(bitmap, 0, 0);
    bitmap.close();
    const { data: pixels } = ctx.getImageData(0, 0, ctx.canvas.width, ctx.canvas.height);
    return new Uint8Array(pixels.buffer);
  },
  picturePNG: async (pixels, width, height) => {
    const canvas = new OffscreenCanvas(width, height);
    canvas.getContext('2d').putImageData(new ImageData(new Uint8ClampedArray(pixels.buffer), width, height), 0, 0);
    return new Uint8Array(await (await canvas.convertToBlob({ type: 'image/png' })).arrayBuffer());
  },
  warm: async (name) => { await compile(name); },
  open: async (id, name) => { instances.set(id, { name, exports: (await WebAssembly.instantiate(await compile(name))).exports }); },
  call(id, name, args) {
    const instance = instances.get(id);
    const fn = instance.exports[name];
    if (typeof fn !== 'function') throw new Error('no export');
    const convert = types[`${instance.name} ${name}`] || [];
    const result = fn(...args.map((arg, i) => (convert[i] || int)(arg)));
    // As text: Go cannot read a BigInt.
    return String(typeof result === 'bigint' ? BigInt.asUintN(64, result) : (result ?? 0) >>> 0);
  },
  read: (id, ptr, n) => memory(id).slice(ptr, ptr + n),
  write: (id, ptr, data) => { memory(id).set(data, ptr); },
  size: (id) => memory(id).length,
  font: async (id, name) => {
    const data = await file(name);
    const { exports } = instances.get(id);
    const ptr = exports.input(data.length) >>> 0;
    memory(id).set(data, ptr);
    exports.font();
  },
  close: (id) => { instances.delete(id); },
  file: async (name) => (await file(name)).slice(),
  // Load first: the time limit of an expansion must not cover the network.
  emmetReady: async (type) => {
    if (typeof CrudeEmmet === 'undefined') {
      await fetch('emmet.js'); // importScripts then finds it in the browser's cache
      importScripts('emmet.js');
    }
    if (type === 'stylesheet') stylesheetIndex ??= await (await fetch('emmet-stylesheet.json')).text();
  },
  emmet: (args) => {
    if (args.type === 'stylesheet') args.stylesheetIndex = stylesheetIndex;
    const result = CrudeEmmet.expand(args);
    return result ? JSON.stringify(result) : '';
  },
};

addEventListener('message', async ({ data: [ticket, name, args] }) => {
  try {
    const result = await work[name](...args);
    postMessage([ticket, null, result], result instanceof Uint8Array ? [result.buffer] : []);
  } catch (error) {
    postMessage([ticket, String(error?.message || error)]);
  }
});
