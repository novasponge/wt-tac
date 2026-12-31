import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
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
globalThis.window = {
  speechSynthesis: { speaking: false, cancel() {}, speak: (u) => { spoken.push([u.lang, u.text]); u.onend(); } },
  setTimeout: () => 0,
  clearTimeout: () => undefined,
};
const { setLanguage } = await vite.ssrLoadModule('/src/i18n/index.ts');
const { speechZh, threatText } = await vite.ssrLoadModule('/src/utils/threatText.ts');
const { speakThreat } = await vite.ssrLoadModule('/src/utils/threatVoice.ts');

test('alerts read naturally in Chinese', () => {
  const zh = (text) => threatText(text, 'zh-CN');
  assert.equal(
    zh('New group of 6, bearing 330, 14 kilometers, 4 hot. Single, bearing 045, 30 kilometers, cold. 2 more.'),
    '新机群6架，方位330，14公里，4架正在接近。另一架，方位045，30公里，正在远离。其他方向还有2架。',
  );
  assert.equal(zh('2 bandits lost. 1 left.'), '2架敌机丢失。还剩1架。');
  assert.equal(zh('2 Patriot launchers destroyed.'), '2部爱国者发射车已被摧毁。');
  assert.equal(zh('Something new.'), 'Something new.');
  assert.equal(threatText('Bandit lost.', 'fr'), 'Bandit lost.');
});

test('every sentence the server is tested with has a translation', async () => {
  const go = await readFile(new URL('../../internal/live8111/threats_test.go', import.meta.url), 'utf8');
  const sentences = [...go.matchAll(/s\.expect\(t, (.+)\)/g)]
    .flatMap((m) => [...m[1].matchAll(/"([^"]+\.)"/g)])
    .map((m) => m[1]);
  assert.ok(sentences.length > 20);
  for (const s of sentences) {
    const left = threatText(s, 'zh-CN').replace(/S-300|SAMP\/T|Nebo/g, '');
    assert.doesNotMatch(left, /[A-Za-z]/, s);
    assert.doesNotMatch(speechZh(threatText(s, 'zh-CN')), /[A-Za-z\d]/, s);
  }
});

test('numbers are written the way they are said', () => {
  assert.equal(speechZh('方位045，30公里'), '方位零四五，三十公里');
  assert.equal(speechZh('方位200，2公里，2架，12架'), '方位二零零，两公里，两架，十二架');
  assert.equal(speechZh('105公里，10公里，21公里'), '一百零五公里，十公里，二十一公里');
  assert.equal(speechZh('2部S-300发射车'), '两部艾斯三百发射车');
});

test('the voice follows the language menu at once', () => {
  const alert = { text: 'Bandit lost. 2 left.', priority: 2 };
  for (const lang of ['en', 'zh-CN', 'en', 'fr']) {
    setLanguage(lang);
    speakThreat(alert);
  }
  assert.deepEqual(spoken, [
    ['en-US', 'Bandit lost. 2 left.'],
    ['zh-CN', '敌机丢失。还剩两架。'],
    ['en-US', 'Bandit lost. 2 left.'],
    ['en-US', 'Bandit lost. 2 left.'],
  ]);
});
