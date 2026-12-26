import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Locator, Page } from '@playwright/test';

export const ffmpeg = (...args: string[]) => execFileSync('ffmpeg', ['-loglevel', 'error', '-y', ...args], { stdio: 'inherit' });

// addPointer draws a mouse pointer, which a headless browser does not. It is a popover, so an open dialog cannot cover it.
export async function addPointer(page: Page) {
  await page.evaluate(() => {
    const pointer = document.createElement('div');
    pointer.popover = 'manual';
    // Set one by one: the app's content policy refuses a style attribute.
    Object.assign(pointer.style, { position: 'fixed', inset: '0 auto auto 0', margin: '0', padding: '0', border: '0', background: 'none', boxShadow: 'none', minWidth: '0', width: '26px', pointerEvents: 'none', overflow: 'visible', filter: 'drop-shadow(0 1px 2px #0006)' });
    pointer.innerHTML = '<svg width="26" height="30" viewBox="0 0 26 30"><path d="M3 2v21l5.6-5 3.5 8 4-1.8-3.5-7.8h7.4z" fill="#111" stroke="#fff" stroke-width="1.8" stroke-linejoin="round"/></svg>';
    document.body.append(pointer);
    pointer.showPopover();
    const layers = () => document.querySelectorAll('dialog[open], :popover-open').length;
    let seen = layers();
    const raise = () => {
      if (layers() !== seen) { pointer.hidePopover(); pointer.showPopover(); seen = layers(); }
      requestAnimationFrame(raise);
    };
    raise();
    addEventListener('mousemove', (event) => { pointer.style.transform = `translate(${event.clientX - 3}px, ${event.clientY - 2}px)`; }, true);
  });
}

// Hand moves the pointer as a person does: it starts slowly, ends slowly and rests before it presses.
export class Hand {
  private x = 640;
  private y = 420;
  constructor(private page: Page) {}
  async to(x: number, y: number) {
    const [fromX, fromY] = [this.x, this.y];
    const steps = Math.round(18 + Math.hypot(x - fromX, y - fromY) / 28);
    for (let step = 1; step <= steps; step++) {
      const eased = (1 - Math.cos((Math.PI * step) / steps)) / 2;
      await this.page.mouse.move(fromX + (x - fromX) * eased, fromY + (y - fromY) * eased);
      await this.page.waitForTimeout(14);
    }
    [this.x, this.y] = [x, y];
  }
  async over(target: Locator) {
    await target.waitFor({ timeout: 8000 });
    const box = (await target.boundingBox())!;
    await this.to(box.x + Math.min(box.width / 2, 90), box.y + box.height / 2);
  }
  async press(target: Locator) {
    await this.over(target);
    await this.page.waitForTimeout(160);
    await this.page.mouse.down();
    await this.page.mouse.up();
  }
  type = (text: string) => this.page.keyboard.type(text, { delay: 24 });
}

const rate = 20;

// film records what happens on the page and saves it as an animated WebP, which plays in a README. A film that took longer
// than seconds, as on a busy computer, is played faster. The last picture stays for two seconds.
// A lower quality leaves traces of earlier pictures behind.
export async function film(page: Page, folder: string, file: string, seconds: number, act: () => Promise<void>) {
  rmSync(folder, { recursive: true, force: true });
  mkdirSync(folder, { recursive: true });
  const cdp = await page.context().newCDPSession(page);
  const frames: { name: string; at: number }[] = [];
  cdp.on('Page.screencastFrame', ({ data, metadata, sessionId }) => {
    const name = `${String(frames.length).padStart(5, '0')}.png`;
    writeFileSync(join(folder, name), Buffer.from(data, 'base64'));
    frames.push({ name, at: metadata.timestamp! });
    cdp.send('Page.screencastFrameAck', { sessionId }).catch(() => {});
  });
  await cdp.send('Page.startScreencast', { format: 'png' });
  await act();
  await cdp.send('Page.stopScreencast');
  frames.sort((a, b) => a.at - b.at);
  const speed = Math.max(1, (frames.at(-1)!.at - frames[0].at) / seconds);
  let shown = 0;
  for (let step = 0; step < ((frames.at(-1)!.at - frames[0].at) / speed + 2) * rate; step++) {
    while (shown < frames.length - 1 && (frames[shown + 1].at - frames[0].at) / speed <= step / rate) shown++;
    copyFileSync(join(folder, frames[shown].name), join(folder, `step-${String(step).padStart(5, '0')}.png`));
  }
  ffmpeg('-framerate', String(rate), '-i', join(folder, 'step-%05d.png'), '-vf', 'scale=1280:-1:flags=lanczos', '-c:v', 'libwebp_anim', '-quality', '92', '-loop', '0', file);
}
