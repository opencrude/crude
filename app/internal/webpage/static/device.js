// The Crude shell that runs on this device. It has the interface of the
// client in crude.wasm, whose shell runs on the computer: connect returns a
// handle, and on(type, data) gets the same events. So the page draws both
// kinds in one way.
/* global crudeDownloads */

const SHELL = 'crude-shell.wasm';
const STOP_WAIT = 8000; // ms for a shell to save its drafts and leave the core

export class DeviceShell {
  constructor() {
    this.module = null;
    this.preparing = null;
  }

  // supported reports a browser that can run the shell. An older one keeps
  // the shell on the computer.
  get supported() {
    return typeof Worker === 'function' && typeof DecompressionStream === 'function' && typeof WebAssembly.compileStreaming === 'function';
  }

  // downloaded reports whether this build's shell is on the device.
  async downloaded() { return this.module !== null || this.supported && await crudeDownloads.ready(SHELL); }

  // prepare downloads what is missing, compiles the shell and keeps it.
  // progress gets the bytes that are here and in all.
  prepare(progress) {
    this.preparing ??= crudeDownloads.load(SHELL, { progress, whole: true })
      .then((response) => WebAssembly.compileStreaming(response))
      .then((module) => {
        this.module = module;
        navigator.storage?.persist?.().catch(() => {}); // the browser must not drop it when space is short
      })
      .catch((error) => { this.preparing = null; throw error; });
    return this.preparing;
  }

  connect({ on, ...options }) {
    const worker = new Worker('shell-worker.js');
    let timer = 0;
    const end = () => {
      clearTimeout(timer);
      worker.terminate();
    };
    const broken = (message) => {
      end();
      on('closed', { reason: 'broken', message });
    };
    worker.onmessage = ({ data: { type, data } }) => {
      if (type === 'stopped') return broken(data);
      if (type === 'closed') end();
      on(type, data);
    };
    worker.onerror = (event) => broken(event.message || 'The interface on this device stopped.');
    worker.postMessage({ start: {
      module: this.module, options,
      env: { TERM: 'xterm-ghostty', COLORTERM: 'truecolor', TERM_PROGRAM: 'ghostty', LANG: 'C.UTF-8' },
    } });
    const call = (method) => (...args) => worker.postMessage({ method, args });
    return {
      input: call('input'), resize: call('resize'), event: call('event'), audio: call('audio'), answer() {},
      close() {
        call('close')();
        timer ||= setTimeout(end, STOP_WAIT);
      },
    };
  }
}
