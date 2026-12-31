import type { Language } from '../i18n';

// The server words alerts in English (internal/live8111/threats.go). Each sentence is
// translated here, so every browser can follow its own language. A sentence without a
// translation stays in English.
const ASPECT: Record<string, string> = { hot: '正在接近', cold: '正在远离', crossing: '横向飞行' };

function aspectZh(aspect: string | undefined): string {
  if (!aspect) return '';
  const some = aspect.match(/^(\d+) hot$/);
  return `，${some ? `${some[1]}架正在接近` : ASPECT[aspect]}`;
}

function nameZh(name: string): string {
  return name
    .replace(/^Patriot\b/, '爱国者')
    .replace(/^Type 03\b/, '03式')
    .replace(/ launchers?$/, '发射车')
    .replace(/ radars?$/, '雷达')
    .replace(/ covers?$/, '护卫防空车');
}

const PLACE = String.raw`bearing (\d{3}), (\d+) kilometers`;
const ASPECTS = String.raw`(?:, (hot|cold|crossing|\d+ hot))?`;
const at = (brg: string, km: string) => `方位${brg}，${km}公里`;

const ZH: [RegExp, (...m: string[]) => string][] = [
  [new RegExp(`^New bandit, ${PLACE}${ASPECTS}$`), (b, k, a) => `新敌机，${at(b, k)}${aspectZh(a)}`],
  [new RegExp(`^Bandit back, ${PLACE}${ASPECTS}$`), (b, k, a) => `敌机重现，${at(b, k)}${aspectZh(a)}`],
  [new RegExp(`^Single, ${PLACE}${ASPECTS}$`), (b, k, a) => `另一架，${at(b, k)}${aspectZh(a)}`],
  [new RegExp(`^New group of (\\d+), ${PLACE}${ASPECTS}$`), (n, b, k, a) => `新机群${n}架，${at(b, k)}${aspectZh(a)}`],
  [new RegExp(`^Group of (\\d+), ${PLACE}${ASPECTS}$`), (n, b, k, a) => `另一机群${n}架，${at(b, k)}${aspectZh(a)}`],
  [new RegExp(`^(\\d+) bandits back, ${PLACE}${ASPECTS}$`), (n, b, k, a) => `${n}架敌机重现，${at(b, k)}${aspectZh(a)}`],
  [/^(\d+) more$/, (n) => `其他方向还有${n}架`],
  [new RegExp(`^New SAM, ${PLACE}$`), (b, k) => `发现新防空导弹，${at(b, k)}`],
  [new RegExp(`^(\\d+) new SAMs, nearest ${PLACE}$`), (n, b, k) => `发现${n}处新防空导弹，最近${at(b, k)}`],
  [/^Bandit lost$/, () => '敌机丢失'],
  [/^(\d+) bandits lost$/, (n) => `${n}架敌机丢失`],
  [/^(\d+) left$/, (n) => `还剩${n}架`],
  [/^No bandits nearby$/, () => '附近没有敌机'],
  [/^Warning, (.+) is active$/, (s) => `警告，${nameZh(s)}正在开火`],
  [/^(\d+) (.+) destroyed$/, (n, s) => `${n}部${nameZh(s)}已被摧毁`],
  [/^(.+) destroyed$/, (s) => `${nameZh(s)}已被摧毁`],
  [/^Threat alerts on$/, () => '威胁语音警报已开启'],
];

export function threatText(text: string, language: Language): string {
  if (language !== 'zh-CN') return text;
  return text
    .split(/(?<=\.)\s+/)
    .map((sentence) => {
      const bare = sentence.replace(/\.$/, '');
      for (const [pattern, zh] of ZH) {
        const m = bare.match(pattern);
        if (m) return `${zh(...m.slice(1))}。`;
      }
      return sentence;
    })
    .join('');
}

const DIGITS = '零一二三四五六七八九';
const digitsZh = (s: string) => s.replace(/\d/g, (d) => DIGITS[Number(d)]);

function numberZh(n: number): string {
  if (n >= 1000) return digitsZh(String(n));
  const h = Math.floor(n / 100);
  const t = Math.floor((n % 100) / 10);
  const u = n % 10;
  let out = h ? `${DIGITS[h]}百` : '';
  if (t) out += (t === 1 && !h ? '' : DIGITS[t]) + '十';
  else if (h && u) out += '零';
  if (u || !n) out += DIGITS[u];
  return out;
}

// Chinese voices skip Latin letters, so system names are spelled by sound.
const SOUNDS: [RegExp, string][] = [
  [/SAMP\/T/g, '萨姆普'],
  [/S-300/g, '艾斯三百'],
  [/Buk-M3/g, '山毛榉'],
  [/IRIS-T SLM/g, '艾瑞斯'],
  [/Nebo(-[A-Z]+)?/g, '涅博'],
  [/03式/g, '零三式'],
];

/** Writes numbers the way they are said: 方位045 digit by digit, 2架 as 两架. */
export function speechZh(text: string): string {
  return SOUNDS.reduce((t, [name, sound]) => t.replace(name, sound), text)
    .replace(/方位(\d{3})/g, (_, d: string) => `方位${digitsZh(d)}`)
    .replace(/(?<!\d)2(?=[架部处公])/g, '两')
    .replace(/\d+/g, (d) => numberZh(Number(d)));
}
