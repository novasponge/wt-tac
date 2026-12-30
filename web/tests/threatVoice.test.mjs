import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { createServer } from 'vite';

const vite = await createServer({
  configFile: false,
  server: { middlewareMode: true, ws: false, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
});
after(() => vite.close());

const spoken = [];
globalThis.SpeechSynthesisUtterance = class {
  constructor(text) {
    this.text = text;
  }
};
const synth = { speaking: false, cancelled: 0, cancel() { this.cancelled++; }, speak: (u) => spoken.push(u) };
globalThis.window = { speechSynthesis: synth, setTimeout: () => 0, clearTimeout: () => undefined };
const { onThreatVoiceProblem, speakThreat, stopThreatVoice, takeNext, toSpeech } =
  await vite.ssrLoadModule('/src/utils/threatVoice.ts');

test('alerts are worded for speech', () => {
  assert.equal(toSpeech('New bandit, bearing 045, 28 kilometers.'), 'New bandit, bearing 0 4 5, 28 kilometers.');
  assert.equal(toSpeech('2 S-300 launchers destroyed.'), '2 S 300 launchers destroyed.');
  assert.equal(toSpeech('New SAM, bearing 180, 9 kilometers.'), 'New Sam, bearing 1 8 0, 9 kilometers.');
});

test('urgent alerts go first and stale ones are dropped', () => {
  const q = [
    { text: 'old', priority: 0, at: 0 },
    { text: 'lost', priority: 2, at: 9000 },
    { text: 'bandit', priority: 0, at: 9500 },
  ];
  assert.equal(takeNext(q, 10000).text, 'bandit');
  assert.equal(takeNext(q, 10000).text, 'lost');
  assert.equal(takeNext(q, 10000), undefined);
});

test('one alert at a time, and a threat interrupts an AI answer', () => {
  synth.speaking = true;
  speakThreat({ text: 'first', priority: 1 });
  assert.equal(synth.cancelled, 1);
  speakThreat({ text: 'later', priority: 2 });
  speakThreat({ text: 'urgent', priority: 0 });
  assert.deepEqual(spoken.map((u) => u.text), ['first']);
  synth.speaking = false;
  spoken[0].onend();
  spoken[0].onend();
  assert.deepEqual(spoken.map((u) => u.text), ['first', 'urgent']);
  spoken[1].onerror({ error: 'interrupted' });
  assert.equal(spoken[2].text, 'later');
  spoken[2].onend();
});

test('a blocked or missing voice is reported, and switching off clears the queue', () => {
  const problems = [];
  onThreatVoiceProblem((m) => problems.push(m));
  spoken.length = 0;
  speakThreat({ text: 'a', priority: 1 });
  spoken[0].onerror({ error: 'not-allowed' });
  speakThreat({ text: 'b', priority: 1 });
  spoken[1].onerror({ error: 'synthesis-failed' });
  assert.match(problems[0], /Click anywhere/);
  assert.match(problems[1], /no working voice/);
  speakThreat({ text: 'c', priority: 1 });
  speakThreat({ text: 'd', priority: 1 });
  stopThreatVoice();
  spoken[2].onend();
  assert.equal(spoken.length, 3);
});
