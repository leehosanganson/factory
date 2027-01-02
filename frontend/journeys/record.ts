import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { CDPSession, Page, TestInfo } from '@playwright/test';

// A journey that runs with JOURNEY_OUT=<folder> also writes down what a person sees: screens.md for agents and for comparing,
// a picture of each screen, and a film with the animations. `pnpm run journey` sets it; see docs/development/design-tools.md.

type Press = { name: string; x: number; y: number; at: number };
type Frame = { file: string; at: number };

// readScreen lists what a person can see or press, one line each: what it is, its words, its size, its place beside or below the
// thing before it, and its look with the names of the code. Only the top dialog is read, because the rest is out of reach.
export function readScreen() {
  const root = getComputedStyle(document.documentElement), names = new Map<string, string>();
  const probe = document.body.appendChild(document.createElement('i'));
  for (const sheet of document.styleSheets) for (const rule of sheet.cssRules) {
    if (!(rule instanceof CSSStyleRule) || !rule.selectorText.includes(':root')) continue;
    for (const key of rule.style) {
      if (!key.startsWith('--') || !CSS.supports('color', root.getPropertyValue(key).trim())) continue;
      probe.style.color = `var(${key})`;
      const value = getComputedStyle(probe).color;
      if (!names.has(value)) names.set(value, key);
    }
  }
  probe.remove();
  const used = new Map<string, string>();
  const color = (value: string) => {
    const name = names.get(value), plain = value.replace(/\s/g, '');
    if (name) used.set(name, plain);
    return name ?? plain;
  };
  const dialogs = [...document.querySelectorAll<HTMLElement>('dialog[open], [role=dialog]')].filter(one => one.checkVisibility());
  const top = dialogs.at(-1) ?? document.body;
  const pressable = 'button, a[href], input, textarea, select, [role=button], [role=option], [role^=menuitem], [contenteditable=true]';
  const lines = [`# ${top === document.body ? 'page' : 'dialog'} "${(top.getAttribute('aria-label') ?? top.querySelector('h1, h2')?.textContent ?? document.title).trim()}"`];
  // How far the middle of a thing is above or below the middle of the thing beside it.
  const shift = (box: DOMRect, other: DOMRect) => { const by = Math.round(box.y + box.height / 2 - other.y - other.height / 2); return Math.abs(by) > 1 ? ` y${by > 0 ? '+' : ''}${by}` : ''; };
  let before: DOMRect | undefined;
  const left = Math.round(top.getBoundingClientRect().x);
  for (const one of top.querySelectorAll<HTMLElement>('*')) {
    const control = one.matches(pressable);
    if (!control && (one.parentElement?.closest(pressable) || ![...one.childNodes].some(node => node.nodeType === 3 && node.textContent!.trim()))) continue;
    const box = one.getBoundingClientRect(), look = getComputedStyle(one);
    if (box.width < 3 || box.height < 3 || !one.checkVisibility({ opacityProperty: true, visibilityProperty: true }) || one.closest('.sr-only')) continue;
    const kind = one.getAttribute('role') ?? ({ A: 'link', BUTTON: 'button', TIME: 'time' } as Record<string, string>)[one.tagName] ?? one.tagName.toLowerCase();
    const field = one instanceof HTMLInputElement || one instanceof HTMLTextAreaElement;
    const shown = one.matches('code[aria-label=Code]') ? '[one-time code]' : one.closest('time') ? 'time' : (field ? one.value || one.placeholder : control ? one.innerText : [...one.childNodes].filter(node => node.nodeType === 3).map(node => node.textContent).join(' ')) || '';
    const words = shown.replace(/\s+/g, ' ').trim().slice(0, 80), label = one.getAttribute('aria-label') ?? '';
    const state = [one.matches(':disabled, [aria-disabled=true]') && 'disabled', one.matches(':checked, [aria-checked=true], [aria-pressed=true], [aria-selected=true], [aria-current]') && 'chosen'].filter(Boolean);
    const place = !before ? `at ${Math.round(box.x)},${Math.round(box.y)}` : box.top >= before.bottom - 1 ? `below ${Math.round(box.top - before.bottom)} x${Math.round(box.x) - left}` : `${box.left >= before.right - 1 ? `right ${Math.round(box.left - before.right)}` : `over x${Math.round(box.x) - left}`}${shift(box, before)}`;
    const paint = look.backgroundColor === 'rgba(0, 0, 0, 0)' ? '' : ` on ${color(look.backgroundColor)}`;
    lines.push([kind, one.classList.length ? `.${one.classList[0]}` : '', JSON.stringify(words || label), words && label && label !== words ? `(${label})` : '', ...state,
      `${Math.round(box.width)}x${Math.round(box.height)}`, place, `${parseFloat(look.fontSize)}/${look.fontWeight} ${color(look.color)}${paint}${look.borderRadius === '0px' ? '' : ` r${parseFloat(look.borderRadius)}`}`].filter(Boolean).join(' '));
    before = box;
  }
  lines.push(`colours ${[...used].sort().map(one => one.join('=')).join(' ')}`);
  return lines.join('\n');
}

// watchPresses tells the recorder what a person presses, before the app reacts.
function watchPresses() {
  addEventListener('pointerdown', event => {
    const one = (event.target as Element).closest<HTMLElement>('button, a, input, textarea, select, label, [role=button], [role=option], [role^=menuitem]');
    const name = one?.getAttribute('aria-label') || one?.innerText || (one instanceof HTMLInputElement && one.labels?.[0]?.textContent) || '';
    void (window as unknown as { journeyPress?: (press: object) => void }).journeyPress?.({ name: name.replace(/\s+/g, ' ').trim().slice(0, 60), x: event.clientX, y: event.clientY });
  }, { capture: true });
}

// backgroundSteps counts the steps that only prepare the journey. They are not part of what is written down.
export function backgroundSteps(feature: string) {
  const part = /^\s*Background:.*\n([\s\S]*?)^\s*(?:@|Rule:|Scenario)/m.exec(feature)?.[1] ?? '';
  return part.split('\n').filter(line => /^\s*(Given|When|Then|And|But|\*) /.test(line)).length;
}

// shorten leaves out the time in which nothing moves, and the middle of a long wait. It gives each frame its seconds in the film.
export function shorten(times: number[], end: number, steps: number[]) {
  const quiet = 1.2, longest = 6;
  const seconds = times.map((at, n) => Math.min(quiet, Math.max(0, (times[n + 1] ?? end) - at)));
  for (const [n, from] of steps.entries()) {
    const to = steps[n + 1] ?? Infinity, inside = times.flatMap((at, i) => at >= from && at < to ? [i] : []);
    let extra = inside.reduce((sum, i) => sum + seconds[i], 0) - longest;
    const middle = (inside.length - 1) / 2;
    for (const i of inside.map((frame, place) => ({ frame, place })).sort((a, b) => Math.abs(a.place - middle) - Math.abs(b.place - middle)).map(one => one.frame)) {
      if (extra <= 0) break;
      const cut = Math.min(extra, seconds[i]);
      seconds[i] -= cut;
      extra -= cut;
    }
  }
  return seconds;
}

export class Recorder {
  private readonly folder: string;
  private readonly skip: number;
  private readonly text: string[] = [];
  private readonly frames: Frame[] = [];
  private readonly steps: { at: number; words: string }[] = [];
  private presses: Press[] = [];
  private readonly allPresses: Press[] = [];
  private seen = 0;
  private screens = 0;
  private last = '';
  private session?: CDPSession;
  private stopped = false;
  private readonly page: Page;
  private readonly info: TestInfo;

  constructor(page: Page, info: TestInfo, out: string, feature: string) {
    this.page = page;
    this.info = info;
    this.folder = join(out, info.project.name);
    this.skip = backgroundSteps(readFileSync(feature, 'utf8'));
    mkdirSync(join(this.folder, 'frames'), { recursive: true });
  }

  async start() {
    await this.page.exposeFunction('journeyPress', (press: Omit<Press, 'at'>) => {
      if (this.seen < this.skip) return;
      const full = { ...press, at: Date.now() / 1000 };
      this.presses.push(full);
      this.allPresses.push(full);
    });
    await this.page.addInitScript(watchPresses);
  }

  async before(words: string) {
    if (this.seen < this.skip) return;
    if (!this.session) await this.film();
    this.steps.push({ at: Date.now() / 1000, words });
  }

  private async film() {
    this.session = await this.page.context().newCDPSession(this.page);
    this.session.on('Page.screencastFrame', ({ data, sessionId, metadata }) => {
      if (this.stopped) return;
      const file = `frames/${String(this.frames.length).padStart(5, '0')}.jpg`;
      writeFileSync(join(this.folder, file), data, 'base64');
      this.frames.push({ file, at: metadata.timestamp! });
      void this.session!.send('Page.screencastFrameAck', { sessionId }).catch(() => {});
    });
    await this.session.send('Page.startScreencast', { format: 'jpeg', quality: 90, everyNthFrame: 1 });
  }

  async after(words: string) {
    if (this.seen++ < this.skip) return;
    // Things that move come to rest first; a ring that turns without an end does not count.
    await this.page.evaluate(() => Promise.race([new Promise(done => setTimeout(done, 1500)),
      Promise.allSettled(document.getAnimations().filter(one => one.effect?.getComputedTiming().iterations !== Infinity).map(one => one.finished))]));
    // A page that is still loading is read again until two readings are the same.
    let screen = await this.page.evaluate(readScreen);
    for (let tries = 0; tries < 10; tries++) {
      await this.page.waitForTimeout(300);
      const before = screen;
      screen = await this.page.evaluate(readScreen);
      if (screen === before && !await this.page.locator('[aria-busy="true"]:visible, .loading-rows:visible').count()) break;
    }
    const pressed = this.presses.splice(0).filter(press => press.name).map(press => `"${press.name}"`);
    const does = pressed.length ? `\npresses ${pressed.join(', ')}` : '';
    if (screen === this.last) { this.text.push(`## ${words}${does}\nsame screen\n`); return; }
    this.last = screen;
    const number = String(++this.screens).padStart(2, '0');
    this.text.push(`## ${words}${does}\npicture ${number}.png\n${screen}\n`);
    await this.page.screenshot({ path: join(this.folder, `${number}.png`) });
  }

  async stop() {
    // A frame that is still on its way would find its folder gone.
    this.stopped = true;
    await this.session?.send('Page.stopScreencast').catch(() => {});
    const { width, height } = this.page.viewportSize()!;
    writeFileSync(join(this.folder, 'screens.md'), `# ${this.info.title}\n${this.info.project.name}, ${width}x${height}\n\n${this.text.join('\n')}`);
    if (this.frames.length) this.join();
    rmSync(join(this.folder, 'frames'), { recursive: true, force: true });
  }

  // join makes the film with ffmpeg, as an animated picture because that plays inside a GitHub issue: every frame for as long as it was on screen, and a dot at each press.
  private join() {
    const seconds = shorten(this.frames.map(frame => frame.at), Date.now() / 1000, this.steps.map(step => step.at));
    const starts: number[] = [];
    seconds.reduce((sum, one, n) => { starts[n] = sum; return sum + one; }, 0);
    const list = this.frames.map((frame, n) => `file '${frame.file}'\nduration ${Math.max(seconds[n], 0.001).toFixed(3)}`).join('\n');
    writeFileSync(join(this.folder, 'frames/list.txt'), list.replaceAll("file 'frames/", "file '"));
    const dots = this.allPresses.map(press => {
      const n = Math.max(0, this.frames.filter(frame => frame.at <= press.at).length - 1), at = starts[n] + Math.min(seconds[n], press.at - this.frames[n].at);
      return `drawbox=x=${Math.round(press.x - 12)}:y=${Math.round(press.y - 12)}:w=24:h=24:color=0xe0541f@0.6:t=fill:enable='between(t,${Math.max(0, at - 0.45).toFixed(2)},${(at + 0.1).toFixed(2)})'`;
    });
    try {
      execFileSync('ffmpeg', ['-loglevel', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', 'frames/list.txt', '-vf', ['fps=15', ...dots, "scale='min(1080,iw)':-2"].join(','),
        '-c:v', 'libwebp_anim', '-q:v', '60', '-loop', '0', 'film.webp'], { cwd: this.folder, stdio: ['ignore', 'ignore', 'pipe'] });
    } catch (error) {
      console.warn((error as NodeJS.ErrnoException).code === 'ENOENT' ? 'No film: install ffmpeg to get one.' : `No film: ${String(error)}`);
    }
  }
}
