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


// A reconnect is not a request for a new microphone. Keep the same track,
// and never move its sound to a new page or a replacement conversation.
async function callFixture() {
  const sent = [], changes = [];
  const player = new PageSound(m => sent.push(m), state => changes.push(state));
  const key = Uint8Array.from({length:16}, (_,i) => i+1);
  const emit = n => player.node.port.onmessage({data:{mic:new Int16Array(480).fill(n)}});
  let stopped = 0;
  const track = {stop: () => stopped++, addEventListener() {}};
  Object.defineProperty(globalThis, 'navigator', {configurable:true, value:{mediaDevices:{
    getUserMedia: async () => ({getTracks: () => [track], getAudioTracks: () => [track]})
  }}});
  globalThis.AudioContext = class {
    audioWorklet = {addModule:async () => {}};
    createMediaStreamSource() { return {connect() {}, disconnect() {}}; }
    async resume() {}
    async close() {}
  };
  globalThis.AudioWorkletNode = class { port = {postMessage() {}}; connect() {} disconnect() {} };
  player.handle(Uint8Array.of(1,2,...key));
  await player.opening;
  return {player, sent, changes, key, emit, stopped:()=>stopped};
}

test('The same call gets the missing sound in order with its age', async () => {
  const {player,sent,changes,key,emit,stopped} = await callFixture();
  emit(1);
  player.handle(Uint8Array.of(7,0,0,0,0,1,0,0,0));
  assert.ok(player.suspend());
  assert.ok(player.suspend());
  emit(2);emit(3);emit(4);
  assert.equal(sent.length,1);
  assert.equal(stopped(),0);
  player.handle(Uint8Array.of(6,...key,1,0,0,0));
  emit(5);emit(6);emit(7);emit(8);
  assert.deepEqual(changes,['lost','back']);
  assert.equal(stopped(),0);
  assert.equal(sent[1][0],5);
  assert.equal(sent[1][1],0);
  const periods = sent.filter(p => p[0] === 4);
  assert.deepEqual(periods.map(p => p[13]), [1,2,3,4,5,6,7,8]);
  assert.deepEqual(periods.map(p => p[1]), [1,2,3,4,5,6,7,8]);
  player.close();assert.equal(stopped(),1);
});

test('End, a different call and the deadline never reopen the microphone', async () => {
  for(const how of ['end','different','timeout']) {
    const {player,sent,key,emit,stopped} = await callFixture();
    const stale=player.node.port.onmessage;
    player.handle([5]);emit(7);
    if(how==='end')player.close();
    if(how==='timeout')player.expire();
    if(how==='different')key[3]++;
    player.handle(Uint8Array.of(6,...key,0,0,0,0));
    stale({data:{mic:new Int16Array(480).fill(8)}});
    assert.equal(stopped(),1,how);
    assert.ok(sent.every(m=>m[0]===3),how);
  }
});

test('An explicit End is not a request to start again', async () => {
  const {player, changes, emit, stopped} = await callFixture();
  player.suspend();
  emit(1);
  player.end();
  assert.deepEqual(changes, ['lost', 'stopped']);
  assert.equal(stopped(), 1);
  assert.equal(player.gap, null);
});

test('A loss beyond 30 seconds never sends a fragment as an instruction', async () => {
  const {player,sent,key,emit}=await callFixture();
  player.suspend();for(let i=0;i<1501;i++)emit(4);
  player.handle(Uint8Array.of(6,...key,0,0,0,0));emit(9);
  assert.deepEqual(Array.from(sent[0]),[5,1,0,0,0,0]);
  assert.equal(sent.length,2);
  assert.equal(sent[1][13],9);
  player.close();
});


test('A silent connection retains the unwritten suffix and plays the answer once', async () => {
  const {player, sent, changes, key, emit} = await callFixture();
  const played = [];
  player.node.port.postMessage = samples => played.push(samples[0]);
  for (let n = 1; n <= 50; n++) emit(n);
  player.lastReceipt -= 8000;
  emit(51);
  assert.deepEqual(changes, ['lost']);
  assert.equal(sent.length, 50);
  player.suspend(); // the stalled socket finally closed
  player.handle(Uint8Array.of(6, ...key, 47, 0, 0, 0));
  emit(52); emit(53); emit(54); emit(55);
  assert.deepEqual(sent.slice(51).map(p => [p[1],p[13]]), [48,49,50,51,52,53,54,55].map(n => [n,n]));
  const frame = Uint8Array.of(7,1,0,0,0,54,0,0,0,2,23,0);
  player.handle(frame);
  player.suspend();
  player.handle(Uint8Array.of(6, ...key, 55, 0, 0, 0));
  player.handle(frame);
  await Promise.resolve();
  assert.deepEqual(played, [23]);
  assert.deepEqual(Array.from(sent.at(-1)), [5,0,1,0,0,0]);
  assert.equal(player.pending.size, 0);
  player.close();
});


test('Delayed receipts on the same socket do not rewind in-flight audio', async () => {
  const {player, sent, changes, emit, stopped} = await callFixture();
  for (let n = 1; n <= 50; n++) emit(n);
  player.lastReceipt -= 8000;
  emit(51);
  for (const through of [25, 50]) player.handle(Uint8Array.of(7,0,0,0,0,through,0,0,0));
  assert.equal(stopped(), 0);
  assert.deepEqual(changes, ['lost', 'back']);
  emit(52);
  assert.deepEqual(sent.filter(m => m[0] === 4).map(m => m[13]), Array.from({length:52}, (_,i) => i+1));
  player.close();
});
