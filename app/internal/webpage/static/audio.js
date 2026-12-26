// The page's microphone and speakers for Crude's voice. The shell asks for
// them with "sound" events (termstream KindSound) and this module answers
// with periods of audio (KindAudio) through the handle's audio method. The
// browser removes the speakers' echo from the microphone, so a person can
// talk over Crude's speech.

const OPEN = 1, PLAY = 2, FLUSH = 3, CLOSE = 4; // termstream Sound*
const SPEAKERS = 0; // termstream SoundSpeakers
const MICROPHONE = 1, TICK = 2, FAILED = 3; // termstream Audio*
const LINK = 24000;

export class PageSound {
  // send delivers one KindAudio payload to the shell.
  constructor(send) {
    this.send = send;
    this.context = null;
    this.node = null;
    this.stream = null;
    this.opening = null;
  }

  handle(payload) {
    switch (payload[0]) {
      case OPEN:
        this.opening = this.open(payload[1]).catch((error) => this.fail(error));
        break;
      case PLAY: {
        const pcm = new Int16Array(payload.buffer.slice(payload.byteOffset + 1, payload.byteOffset + payload.length));
        (this.opening || Promise.resolve()).then(() => this.node?.port.postMessage(pcm, [pcm.buffer]));
        break;
      }
      case FLUSH:
        (this.opening || Promise.resolve()).then(() => this.node?.port.postMessage('flush'));
        break;
      case CLOSE:
        this.close();
        break;
    }
  }

  async open(mode) {
    this.close();
    const listen = mode !== SPEAKERS;
    if (listen) {
      if (!navigator.mediaDevices?.getUserMedia) throw new Error('This browser gives Crude no microphone. Open Crude over HTTPS.');
      this.stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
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
    const node = new AudioWorkletNode(context, 'crude-voice', {
      numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1], processorOptions: { listen },
    });
    node.port.onmessage = ({ data }) => {
      if (data.mic) {
        const bytes = new Uint8Array(1 + data.mic.byteLength);
        bytes[0] = MICROPHONE;
        bytes.set(new Uint8Array(data.mic.buffer), 1);
        this.send(bytes);
      } else if (data.tick) {
        this.send(new Uint8Array([TICK, ...uvarint(data.tick)]));
      }
    };
    if (this.stream) {
      context.createMediaStreamSource(this.stream).connect(node);
      this.stream.getAudioTracks()[0]?.addEventListener('ended', () => this.fail(new Error('The microphone stopped.')));
    }
    node.connect(context.destination);
    this.node = node;
    await context.resume();
  }

  fail(error) {
    const denied = error?.name === 'NotAllowedError' || error?.name === 'SecurityError';
    const words = denied ? 'Crude cannot use the microphone. Allow the microphone for this page in the browser settings.'
      : String(error?.message || error || 'The sound devices stopped.');
    this.send(new Uint8Array([FAILED, ...new TextEncoder().encode(words)]));
    this.close();
  }

  close() {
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
