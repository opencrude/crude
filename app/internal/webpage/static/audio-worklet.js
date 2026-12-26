// The audio thread of the page's sound devices (audio.js). It turns the
// microphone into 20 ms periods of 24 kHz 16-bit PCM for the shell, and plays
// the shell's speech from a small buffer that rides out network jitter.
/* global sampleRate, registerProcessor, AudioWorkletProcessor */

const LINK = 24000; // the voice link's rate (internal/audio LinkRate)
const PERIOD = 480; // 20 ms at LINK
const PREBUFFER = LINK * 0.08; // speech waits for 80 ms before it starts

class CrudeVoice extends AudioWorkletProcessor {
  constructor({ processorOptions }) {
    super();
    this.listen = processorOptions.listen;
    this.ratio = sampleRate / LINK; // device samples per link sample
    this.period = new Int16Array(PERIOD);
    this.filled = 0;
    this.phase = 0; // position between device samples while recording
    this.carry = 0;
    this.speech = []; // Float32Arrays at LINK
    this.head = 0; // read position in speech[0], in link samples
    this.queued = 0;
    this.playing = false;
    this.waited = 0; // link samples a short sound has waited to start
    this.ticks = 0; // device samples since the last tick without a microphone
    this.port.onmessage = ({ data }) => {
      if (data === 'flush') {
        this.speech = [];
        this.head = this.queued = this.waited = 0;
        this.playing = false;
        return;
      }
      const pcm = new Float32Array(data.length);
      for (let i = 0; i < data.length; i++) pcm[i] = data[i] / 32768;
      this.speech.push(pcm);
      this.queued += pcm.length;
    };
  }

  // record low-passes and decimates the microphone to LINK by averaging the
  // device samples of each link sample.
  record(input) {
    for (let i = 0; i < input.length; i++) {
      this.carry += input[i];
      this.phase += 1;
      if (this.phase >= this.ratio) {
        const value = this.carry / this.phase;
        this.phase -= this.ratio;
        this.carry = 0;
        this.period[this.filled++] = Math.max(-32768, Math.min(32767, Math.round(value * 32768)));
        if (this.filled === PERIOD) {
          this.port.postMessage({ mic: this.period.slice() });
          this.filled = 0;
        }
      }
    }
  }

  // play fills out from the speech buffer, stepping by 1/ratio link samples
  // per device sample with linear interpolation.
  play(out) {
    if (!this.playing && this.queued > 0) {
      // Start once 80 ms are here, or once a shorter sound waited as long.
      this.waited += out.length / this.ratio;
      this.playing = this.queued >= PREBUFFER || this.waited >= PREBUFFER;
    }
    if (!this.playing) {
      out.fill(0);
      return;
    }
    const step = 1 / this.ratio;
    for (let i = 0; i < out.length; i++) {
      const chunk = this.speech[0];
      if (!chunk) {
        out.fill(0, i);
        this.playing = false;
        this.waited = 0;
        return;
      }
      const at = Math.floor(this.head);
      const next = at + 1 < chunk.length ? chunk[at + 1] : (this.speech[1]?.[0] ?? chunk[at]);
      const frac = this.head - at;
      out[i] = chunk[at] * (1 - frac) + next * frac;
      this.head += step;
      while (this.speech[0] && this.head >= this.speech[0].length) {
        this.head -= this.speech[0].length;
        this.queued -= this.speech[0].length;
        this.speech.shift();
      }
    }
  }

  process(inputs, outputs) {
    const out = outputs[0][0];
    if (out) this.play(out);
    const input = inputs[0]?.[0];
    if (this.listen) {
      if (input) this.record(input);
    } else {
      this.ticks += out ? out.length : 128;
      const period = PERIOD * this.ratio;
      while (this.ticks >= period) {
        this.ticks -= period;
        this.port.postMessage({ tick: PERIOD });
      }
    }
    return true;
  }
}

registerProcessor('crude-voice', CrudeVoice);
