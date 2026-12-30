import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { createServer } from 'vite';

const vite = await createServer({
  configFile: false,
  server: { middlewareMode: true, ws: false, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
});
after(() => vite.close());

// The smallest browser the store needs: storage, speech and a server connection.
const saved = new Map();
const spoken = [];
let socket;
const localStorage = { getItem: (k) => saved.get(k) ?? null, setItem: (k, v) => saved.set(k, String(v)) };
Object.defineProperty(globalThis, 'localStorage', { value: localStorage, configurable: true });
globalThis.SpeechSynthesisUtterance = class {
  constructor(text) {
    this.text = text;
  }
};
globalThis.WebSocket = class {
  static OPEN = 1;
  static CONNECTING = 0;
  constructor() {
    socket = this;
  }
  close() {}
};
globalThis.window = {
  localStorage,
  location: { protocol: 'http:', host: '127.0.0.1:8787', search: '' },
  speechSynthesis: { speaking: false, cancel() {}, speak: (u) => { spoken.push(u.text); u.onend(); } },
  setTimeout: () => 0,
  clearTimeout: () => undefined,
};
const { useTacStore } = await vite.ssrLoadModule('/src/store/useTacStore.ts');
const receive = (payload) => socket.onmessage({ data: JSON.stringify({ type: 'threat_alert', payload }) });
const alert = (id, text) => ({ id, kind: 'air_new', text, priority: 0, tsMs: id });

test('alerts are off until chosen: listed, but not spoken', () => {
  useTacStore.getState().connectWS();
  assert.equal(useTacStore.getState().threatVoice, false);
  receive(alert(1, 'New bandit, bearing 090, 20 kilometers.'));
  assert.equal(useTacStore.getState().threatAlerts.length, 1);
  assert.deepEqual(spoken, []);
});

test('switched on: confirms by voice, speaks alerts and remembers the choice', () => {
  useTacStore.getState().setThreatVoice(true);
  receive(alert(2, 'Bandit lost. No bandits nearby.'));
  assert.deepEqual(spoken, ['Threat alerts on.', 'Bandit lost. No bandits nearby.']);
  assert.equal(saved.get('wt_tac_threat_voice'), '1');
});

test('switched off: silent again, and the choice is remembered', () => {
  spoken.length = 0;
  useTacStore.getState().setThreatVoice(false);
  receive(alert(3, 'New SAM, bearing 180, 9 kilometers.'));
  assert.deepEqual(spoken, []);
  assert.equal(saved.get('wt_tac_threat_voice'), '0');
});

test('the list keeps the 30 newest, and a broken message is ignored', () => {
  for (let i = 10; i < 50; i++) receive(alert(i, `alert ${i}`));
  receive({ id: 99 });
  const list = useTacStore.getState().threatAlerts;
  assert.equal(list.length, 30);
  assert.equal(list[0].text, 'alert 49');
});
