import { test } from 'node:test';
import assert from 'node:assert/strict';
import { PageSound } from '../internal/webpage/static/audio.js';

test('Stop owns a microphone even while permission is pending', async () => {
  const requests = [], sent = [];
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: {
    mediaDevices: { getUserMedia: () => new Promise((resolve, reject) => requests.push({resolve, reject})) },
  }});
  const player = new PageSound(m => sent.push(m));
  let stopped = 0;
  player.handle([1, 1]);
  const first = player.opening;
  player.handle([4]);
  player.handle([1, 1]);
  const second = player.opening;
  requests[0].resolve({getTracks: () => [{stop: () => stopped++}]});
  await first;
  assert.equal(stopped, 1);
  assert.equal(sent.length, 0, 'old permission disrupted a replacement');
  player.close();
  requests[1].reject(new Error('late permission denial'));
  await second;
  assert.equal(sent.length, 0);
});
