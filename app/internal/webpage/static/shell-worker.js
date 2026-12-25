// The worker of a Crude shell that runs in this browser. The whole interface
// works here, so it never holds the page's fingers and frames; the page only
// draws. Messages in are the calls of the client's handle, and messages out
// are its on(type, data) events (app/internal/pagebridge).
/* global importScripts, crudeDeviceFiles */
'use strict';

importScripts('device-files.js');

const files = new crudeDeviceFiles.DeviceFiles((changes) => crudeDeviceFiles.images.save(changes), (text) => console.log(text));
globalThis.fs = files.fs;
globalThis.path = { resolve: (...parts) => files.resolve(parts.at(-1).startsWith('/') ? parts.at(-1) : parts.join('/')) };
let directory = '/home';
globalThis.process = {
  pid: 1, ppid: 0,
  getuid: () => 1000, getgid: () => 1000, geteuid: () => 1000, getegid: () => 1000, getgroups: () => [1000],
  umask: () => 0o077,
  cwd: () => directory,
  chdir: (to) => { directory = files.resolve(to); },
};
importScripts('wasm_exec.js');

// The shell shows times of the computer, so it uses the computer's clock. That
// of a phone can be minutes away, and "5 minutes ago" would then be wrong.
let ahead = 0; // ms
globalThis.crudeMoveClock = (ms) => { ahead += ms; };
function useClock(go) {
  go.importObject.gojs['runtime.walltime'] = (sp) => {
    sp >>>= 0;
    const ms = Math.round(Date.now() + ahead);
    go.mem.setBigInt64(sp + 8, BigInt(Math.floor(ms / 1000)), true);
    go.mem.setInt32(sp + 16, ms % 1000 * 1000000, true);
  };
}

let handle = null;
const waiting = [];
const turn = new MessageChannel();
let turning = false;

function flush() {
  turning = false;
  for (const { method, args } of waiting.splice(0)) handle[method](...args);
}
turn.port2.onmessage = flush;

// send moves the bytes of an event instead of copying them.
function send(type, data) {
  const bytes = data instanceof Uint8Array ? data : data?.data instanceof Uint8Array ? data.data : null;
  postMessage({ type, data }, bytes ? [bytes.buffer] : []);
}

async function start({ module, options, env }) {
  const go = new Go();
  useClock(go);
  go.env = { HOME: '/home', CRUDE_HOME: '/home', TMPDIR: '/tmp', ...env };
  const ready = new Promise((resolve) => { globalThis.crudeClientReady = resolve; });
  const [saved, instance] = await Promise.all([
    // A device that keeps no files still runs; it only forgets its drafts.
    crudeDeviceFiles.images.load().catch((error) => { console.warn('crude: no files on this device', error); return new Map(); }),
    WebAssembly.instantiate(module, go.importObject),
  ]);
  files.load(saved);
  files.makeParents('/home/x');
  files.makeParents('/tmp/x');
  go.run(instance).then(() => send('stopped', 'The interface on this device stopped.'));
  await ready;
  handle = globalThis.crudeClient.connect({
    ...options,
    on: (type, data) => {
      if (type !== 'closed') {
        send(type, data);
        return;
      }
      // Drafts must be on the device before the page ends this worker.
      files.settled().then(() => send('closed', data));
    },
  });
  flush();
}

addEventListener('message', ({ data }) => {
  if (data.start) {
    start(data.start).catch((error) => send('stopped', String(error?.message || error)));
    return;
  }
  // The shell draws before it takes the next message. What waits behind a
  // drawing goes to it together, so a flick never builds a queue: the turn
  // that flushes comes after every message that is already here.
  const last = waiting.at(-1);
  if (data.method === 'input' && typeof data.args[0] === 'string' && last?.method === 'input' && typeof last.args[0] === 'string') last.args[0] += data.args[0];
  else waiting.push(data);
  if (handle && !turning) {
    turning = true;
    turn.port1.postMessage(0);
  }
});
