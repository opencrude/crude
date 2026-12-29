// The page's microphone and speakers for Crude's voice. The shell asks for
// them with "sound" events (termstream KindSound) and this module answers
// with periods of audio (KindAudio) through the handle's audio method. The
// browser removes the speakers' echo from the microphone, so a person can
// talk over Crude's speech.

const OPEN = 1, PLAY = 2, FLUSH = 3, CLOSE = 4, LOST = 5, BACK = 6, PACKET = 7; // termstream Sound*
const SPEAKERS = 0; // termstream SoundSpeakers
const MICROPHONE = 1, TICK = 2, FAILED = 3, PERIOD = 4, RESTORED = 5; // termstream Audio*
const LINK = 24000;
const MAX_GAP = 120000;
const KEPT = 30000 / 20; // worklet periods; retained only by this page

export class PageSound {
  // send delivers one KindAudio payload to the shell.
  constructor(send, report = () => {}) {
    this.report = report;
    this.call = null;
    this.gap = null;
    this.send = send;
    this.context = null;
    this.node = null;
    this.stream = null;
    this.opening = null;
    this.generation = 0;
  }

  handle(payload) {
    const generation = this.generation;
    switch (payload[0]) {
      case OPEN: {
        this.close();
        // Only Talk carries a call label. Reading and dictation are one-shot.
        this.call = payload.length > 2 ? payload.slice(2) : null;
        if (this.call) {
          this.pending = new Map();
          this.epoch = this.lastReceipt = performance.now();
          this.captured = this.sent = this.confirmed = this.played = 0;
        }
        const owner = this.generation;
        this.opening = this.open(payload[1], owner).catch(error => {
          if (owner === this.generation) this.fail(error);
        });
        break;
      }
      case LOST:
        this.suspend();
        break;
      case BACK:
        this.resume(payload.subarray(1, 17), new DataView(payload.buffer, payload.byteOffset).getUint32(17, true));
        break;
      case PACKET:
        this.packet(payload);
        break;
      case PLAY: {
        const pcm = new Int16Array(payload.buffer.slice(payload.byteOffset + 1, payload.byteOffset + payload.length));
        (this.opening || Promise.resolve()).then(() => generation === this.generation && this.node?.port.postMessage(pcm, [pcm.buffer]));
        break;
      }
      case FLUSH:
        (this.opening || Promise.resolve()).then(() => generation === this.generation && this.node?.port.postMessage('flush'));
        break;
      case CLOSE:
        this.close();
        break;
    }
  }

  async open(mode, owner) {
    const listen = mode !== SPEAKERS;
    if (listen) {
      if (!navigator.mediaDevices?.getUserMedia) throw new Error('This browser gives Crude no microphone. Open Crude over HTTPS.');
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
      // Permission may resolve after Stop, disconnect or a newer call.
      if (owner !== this.generation) {
        stream.getTracks().forEach(track => track.stop());
        return;
      }
      this.stream = stream;
    }
    // The link's own rate saves resampling; a browser that refuses it for a
    // microphone gets its usual rate, and the worklet resamples.
    let context;
    try {
      context = new AudioContext({ sampleRate: LINK, latencyHint: 'interactive' });
      if (this.stream) context.createMediaStreamSource(this.stream).disconnect();
    } catch {
      context?.close();
      context = new AudioContext({ latencyHint: 'interactive' });
    }
    this.context = context;
    await context.audioWorklet.addModule('audio-worklet.js');
    if (owner !== this.generation) return;
    const node = new AudioWorkletNode(context, 'crude-voice', {
      numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1], processorOptions: { listen },
    });
    node.port.onmessage = ({ data }) => {
      if (owner !== this.generation) return;
      if (data.mic) {
        this.microphone(data.mic);
      } else if (data.tick) {
        this.send(new Uint8Array([TICK, ...uvarint(data.tick)]));
      }
    };
    if (this.stream) {
      context.createMediaStreamSource(this.stream).connect(node);
      this.stream.getAudioTracks()[0]?.addEventListener('ended', () => {
        if (owner === this.generation) this.fail(new Error('The microphone stopped.'));
      });
    }
    node.connect(context.destination);
    this.node = node;
    await context.resume();
  }

  get waiting() { return !!this.gap?.timer; }

  // Keep the original track, not a permission to open another one. Neither
  // the label nor the sound belongs in storage or in a new tab.
  suspend(stalled = false) {
    if (!this.call || !this.node || !this.stream) return false;
    if (this.waiting) {
      if (!stalled) this.gap.stalled = false; // a new attachment must identify itself
      return true;
    }
    const gap = this.gap = { stalled, lost: false, until: performance.now() + MAX_GAP };
    gap.timer = setTimeout(() => { if (this.gap === gap) this.expire(); }, MAX_GAP);
    this.report('lost');
    return true;
  }

  expire() {
    if (this.waiting) this.fail(new Error('The connection did not return in two minutes. Start Talk again.'));
  }

  confirm(through) {
    if (through > this.sent) return false;
    if (through > this.confirmed) this.lastReceipt = performance.now();
    while (this.confirmed < through) this.pending.delete(++this.confirmed);
    return true;
  }

  packet(payload) {
    if (!this.call || (this.waiting && !this.gap.stalled)) return;
    const header = new DataView(payload.buffer, payload.byteOffset);
    const seq = header.getUint32(1, true), through = header.getUint32(5, true);
    const advancing = through > this.confirmed;
    if (seq > this.played + 1 || !this.confirm(through)) return this.fail(new Error('The call ended. Start Talk again.'));
    if (this.waiting && advancing) this.resume(this.call, through);
    if (!seq || seq <= this.played || !this.call) return;
    this.handle(payload.subarray(9));
    this.played = seq;
  }

  resume(call, through) {
    const gap = this.gap;
    if (!this.call) return;
    if (call.length !== this.call.length || !call.every((b, i) => this.call[i] === b) ||
        through < this.confirmed || !this.confirm(through)) {
      this.fail(new Error('The call ended. Start Talk again.'));
      return;
    }
    if (!this.waiting) return;
    if (performance.now() >= gap.until) return this.expire();
    clearTimeout(gap.timer);
    this.gap = null;
    this.lastReceipt = performance.now();
    // A replacement socket starts at the receiver's position. A stalled
    // socket still owns its in-flight writes, including later receipts.
    if (!gap.stalled) this.sent = through;
    if (gap.lost) this.captured = this.sent;
    const back = Uint8Array.of(RESTORED, Number(gap.lost), 0, 0, 0, 0);
    new DataView(back.buffer).setUint32(2, this.played, true);
    this.send(back);
    this.report('back');
  }

  microphone(mic) {
    if (!this.call) {
      const bytes = new Uint8Array(1 + mic.byteLength);
      bytes[0] = MICROPHONE;
      bytes.set(new Uint8Array(mic.buffer, mic.byteOffset, mic.byteLength), 1);
      this.send(bytes);
      return;
    }
    const now = performance.now();
    if (this.sent === this.confirmed) this.lastReceipt = now;
    if (!this.waiting && now - this.lastReceipt > 3000) this.suspend(true);
    if (this.waiting && now >= this.gap.until) return this.expire();
    if (this.gap?.lost) return;
    if (this.pending.size === KEPT) {
      // Do not turn the surviving end of a long instruction into a new one.
      if (!this.waiting) this.suspend(true);
      this.pending.clear();
      this.gap.lost = true;
      return;
    }
    this.pending.set(++this.captured, { mic, at: Math.round(now - this.epoch) });
    if (this.waiting) return;
    // Limit a silent socket to 50 outstanding periods. Only the receiver
    // confirms them, never a successful WebSocket send. Drain at 2x; the
    // core's pendingSpeech still clocks service audio at the capture rate.
    for (let i = 0; i < 2 && this.sent < this.captured && this.sent - this.confirmed < 50; i++) {
      const frame = this.pending.get(++this.sent);
      const bytes = new Uint8Array(13 + frame.mic.byteLength);
      bytes[0] = PERIOD;
      const header = new DataView(bytes.buffer);
      header.setUint32(1, this.sent, true);
      header.setUint32(5, this.played, true);
      header.setUint32(9, frame.at, true);
      bytes.set(new Uint8Array(frame.mic.buffer, frame.mic.byteOffset, frame.mic.byteLength), 13);
      this.send(bytes);
    }
  }

  end() {
    if (!this.waiting) return;
    this.close('stopped');
    this.send(new Uint8Array([FAILED, ...new TextEncoder().encode('The call ended.')]));
  }

  fail(error) {
    const denied = error?.name === 'NotAllowedError' || error?.name === 'SecurityError';
    const words = denied ? 'Crude cannot use the microphone. Allow the microphone for this page in the browser settings.'
      : String(error?.message || error || 'The sound devices stopped.');
    this.close();
    this.send(new Uint8Array([FAILED, ...new TextEncoder().encode(words)]));
  }

  close(reason = 'ended') {
    const waiting = this.waiting;
    this.generation++;
    clearTimeout(this.gap?.timer);
    this.pending = this.gap = this.call = null;
    if (waiting) this.report(reason);
    this.opening = null;
    if (this.node) this.node.port.onmessage = null;
    this.node?.disconnect();
    this.node = null;
    this.stream?.getTracks().forEach((track) => track.stop());
    this.stream = null;
    this.context?.close().catch(() => {});
    this.context = null;
  }
}

function uvarint(n) {
  const out = [];
  while (n >= 0x80) {
    out.push((n & 0x7f) | 0x80);
    n >>>= 7;
  }
  out.push(n);
  return out;
}
