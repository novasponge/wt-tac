import { useLanguage } from '../i18n';
import type { ThreatAlert } from '../types';
import { speechZh, threatText } from './threatText';

const STORAGE_KEY = 'wt_tac_threat_voice';
const MAX_AGE_MS = 8000; // an older alert is no longer true enough to say

export function loadThreatVoice(): boolean {
  try {
    return window.localStorage.getItem(STORAGE_KEY) === '1';
  } catch {
    return false;
  }
}

export function saveThreatVoice(on: boolean): void {
  try {
    window.localStorage.setItem(STORAGE_KEY, on ? '1' : '0');
  } catch {
    // Keep the choice for this session only
  }
}

/** "bearing 045" is read digit by digit; "S-300" without the dash. */
export function toSpeech(text: string): string {
  return text
    .replace(/bearing (\d)(\d)(\d)/g, 'bearing $1 $2 $3')
    .replace(/S-300/g, 'S 300')
    .replace(/SAMP\/T/g, 'Samp T')
    .replace(/Buk-M3/g, 'Buk')
    .replace(/\bSAMs\b/g, 'Sams')
    .replace(/\bSAM\b/g, 'Sam');
}

interface Item {
  text: string;
  priority: number;
  at: number;
}

/** Takes the most urgent alert that is still fresh and drops the stale ones. */
export function takeNext(queue: Item[], now: number): Item | undefined {
  const fresh = queue.filter((i) => now - i.at <= MAX_AGE_MS);
  queue.length = 0;
  if (fresh.length === 0) return undefined;
  const next = fresh.reduce((a, b) => (b.priority < a.priority ? b : a));
  queue.push(...fresh.filter((i) => i !== next));
  return next;
}

const queue: Item[] = [];
let speaking = false;
let onProblem: (message: string) => void = () => undefined;

export function onThreatVoiceProblem(handler: (message: string) => void): void {
  onProblem = handler;
}

function pump(): void {
  if (speaking) return;
  if (typeof window === 'undefined' || !('speechSynthesis' in window)) {
    if (queue.length > 0) onProblem('This browser cannot speak. Open WT-TAC in Firefox or Chrome.');
    queue.length = 0;
    return;
  }
  const item = takeNext(queue, Date.now());
  if (!item) return;
  const synth = window.speechSynthesis;
  // A threat matters more than a long AI answer that is still being read out.
  if (synth.speaking) synth.cancel();
  const language = useLanguage.getState();
  const text = threatText(item.text, language);
  const chinese = text !== item.text;
  const u = new SpeechSynthesisUtterance(chinese ? speechZh(text) : toSpeech(text));
  u.lang = chinese ? 'zh-CN' : 'en-US';
  u.rate = 1.1;
  speaking = true;
  let finished = false;
  const done = () => {
    if (finished) return;
    finished = true;
    window.clearTimeout(watchdog);
    speaking = false;
    pump();
  };
  // Some browsers never report the end of an utterance.
  const watchdog = window.setTimeout(done, 12000);
  u.onend = done;
  u.onerror = (e) => {
    if (e.error === 'not-allowed') {
      onProblem('Click anywhere on this page once to allow voice alerts.');
    } else if (e.error !== 'canceled' && e.error !== 'interrupted') {
      onProblem('This browser has no working voice. Check its speech settings or try Firefox.');
    }
    done();
  };
  synth.speak(u);
}

export function speakThreat(alert: Pick<ThreatAlert, 'text' | 'priority'>): void {
  queue.push({ text: alert.text, priority: alert.priority, at: Date.now() });
  pump();
}

export function stopThreatVoice(): void {
  queue.length = 0;
  if (speaking) window.speechSynthesis.cancel();
}
