import { test, expect } from './fixture.js';
import { openReview, result } from './review-mock.js';

const file = (id: number, title: string, media: string) => ({
  kind: 'file', group: 'changed', job_id: 'run-1', project: 'site', asset_id: `A-${id}`, title, media,
  size: 1759000, removable: false, at: '2026-12-21T10:00:00Z',
});

test('a ticket shows the files at the result and under Changed', async ({ page }, info) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  const { png, webm } = await page.evaluate(async () => {
    const canvas = document.createElement('canvas');
    canvas.width = 400; canvas.height = 280;
    const ctx = canvas.getContext('2d')!;
    ctx.fillStyle = '#dce8da'; ctx.fillRect(0, 0, 400, 280);
    ctx.fillStyle = '#264a40'; ctx.font = 'bold 44px serif'; ctx.fillText('Market day', 74, 124);
    ctx.font = '24px sans-serif'; ctx.fillText('Saturdays  9–2', 106, 178);
    const png = canvas.toDataURL().split(',')[1];
    const stream = canvas.captureStream(15);
    const recorder = new MediaRecorder(stream, { mimeType: 'video/webm;codecs=vp8' });
    const movie = new Promise<Blob>(resolve => { recorder.ondataavailable = event => resolve(event.data); });
    recorder.start();
    for (let i = 0; i < 10; i++) {
      ctx.fillRect(75 + i * 25, 200, 20, 2);
      await new Promise(resolve => setTimeout(resolve, 80));
    }
    recorder.stop();
    const webm = btoa(String.fromCharCode(...new Uint8Array(await (await movie).arrayBuffer())));
    stream.getTracks().forEach(track => track.stop());
    return { png, webm };
  });
  await page.route('**/ui/api/v1/assets/A-1/content/run-1', route => route.fulfill({ contentType: 'image/png', body: Buffer.from(png, 'base64') }));
  await page.route('**/ui/api/v1/assets/A-2/content/run-1', route => route.fulfill({ status: 200, contentType: 'video/webm', body: Buffer.from(webm, 'base64') }));
  await openReview(page, { thread: { title: 'Design the market sign' }, jobs: [result({ agent: 'Designer', reply: 'I drew the sign and made a short film.', changes: [], pull_request: undefined })],
    assets: [file(1, 'Market sign.png', 'image/png'), file(2, 'Market day.webm', 'video/webm'), file(3, 'Market sign.fig', 'application/octet-stream')] });
  const image = page.getByRole('button', { name: 'Open Market sign.png' });
  await expect(image).toBeVisible();
  await expect(page.getByText('No files were changed.', { exact: true })).toHaveCount(0);
  const changed = page.getByRole('region', { name: 'Changed' });
  await expect(changed.getByRole('link', { name: /Market sign.fig/ }).getByRole('img', { name: 'Designer' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Download Market sign.fig' })).toHaveAttribute('download', 'Market sign.fig');
  const film = page.locator('video[aria-label="Market day.webm"]');
  await expect(film).toHaveJSProperty('muted', true);
  await expect(film).toHaveJSProperty('controls', true);
  await film.evaluate(async (video: HTMLVideoElement) => { await video.play(); video.pause(); });
  await image.press('Enter');
  await expect(page.getByRole('dialog', { name: 'Market sign.png' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(image).toBeFocused();
  await image.evaluate((button: HTMLElement) => button.blur());
  for (const width of [1440, 820, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 1000 });
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'no-preference' });
      await image.scrollIntoViewIfNeeded();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      if (process.env.FACTORY_FILE_PICTURES && !info.repeatEachIndex) await page.screenshot({ path: `../bin/pictures/${width}-${colorScheme}.png` });
    }
  }
});

test('Changed credits the latest contributor while each message keeps its own download', async ({ page }) => {
  const design = file(1, 'Sign.fig', 'application/octet-stream');
  await openReview(page, {
    jobs: [result({ agent: 'Designer' })],
    entries: [{ id: 'reply:run-2', kind: 'agent_reply', author_kind: 'agent', author: 'helper', author_name: 'Product',
      created_at: design.at, reply_state: 'done', body: 'Updated the sign.' }],
    assets: [{ ...design, job_id: 'run-2' }, design],
  });
  const current = page.getByRole('region', { name: 'Changed' }).getByRole('link', { name: /Sign.fig/ });
  await expect(current).toHaveAttribute('href', '/ui/api/v1/assets/A-1/content/run-2');
  await expect(current.getByRole('img', { name: 'Product' })).toBeVisible();
  for (const [kind, version] of [['result', 'run-1'], ['agent_reply', 'run-2']]) {
    await expect(page.locator(`[data-kind=${kind}]`).getByRole('link', { name: 'Download Sign.fig' }))
      .toHaveAttribute('href', '/ui/api/v1/assets/A-1/content/' + version);
  }
});

test('consecutive file-only results keep both downloads and an earlier refusal', async ({ page }) => {
  const design = file(1, 'Sign.fig', 'application/octet-stream');
  const jobs = ['refused', 'run-1', 'run-2'].map(id => result({ id, reply: undefined, changes: [], pull_request: undefined }));
  await openReview(page, { jobs, assets: [
    { ...design, job_id: 'run-2' }, design,
    { kind: 'refusal', job_id: 'refused', title: 'Draft.fig', refusal: 'Too large', at: design.at, removable: false },
  ] });
  for (const id of ['run-1', 'run-2']) {
    await expect(page.locator(`[data-row="job:${id}"]`).getByRole('link', { name: 'Download Sign.fig' }))
      .toHaveAttribute('href', '/ui/api/v1/assets/A-1/content/' + id);
  }
  await expect(page.getByText('Draft.fig: Too large')).toBeVisible();
});
