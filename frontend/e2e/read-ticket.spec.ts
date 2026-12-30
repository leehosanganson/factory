import { expect, test, type Page } from './fixture.js';
import { openReview, requestID, result } from './review-mock.js';

const code = 'const delay = Math.max(0, arrival - departure); // Keep the first train of the day on the chart';
const intro = 'Compare the morning trains before the winter timetable starts. Keep every stop on the same scale so we can spot the late services and tell which connections need more time.';
const description = [
  '## Northbound connections', intro,
  '- [x] Compare the two busiest stations', '- [ ] Check the last connection on Sundays',
  '```js', code, 'return delay > 10 ? "late" : "on time";', '```',
  '| Station | Weekday | Sunday | Change |', '| --- | --- | --- | --- |', '| Riverside | 08:12 | 08:19 | +7 min |', '| Park Lane | 08:21 | 08:30 | +9 min |',
  '![Morning](#asset/A-13)', '![Evening](evening.png)',
  '> Check A-72 and #35 at https://example.org/trains.',
].join('\n');

async function open(page: Page, body = description) {
  const assets = [
    { asset_id: 'A-13', kind: 'picture', file: 'morning.png', title: 'Morning', project: 'rail' },
    { asset_id: 'A-14', kind: 'picture', file: 'evening.png', title: 'Evening', project: 'rail' },
  ];
  await page.route('**/ui/api/v1/assets?*', route => route.fulfill({ json: { assets, incomplete: false } }));
  const charts = await page.evaluate(() => ['Morning', 'Evening'].map((label, index) => {
    const canvas = document.createElement('canvas');
    canvas.width = 720;
    canvas.height = 114;
    const ctx = canvas.getContext('2d')!;
    ctx.fillStyle = '#172640';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = 'white';
    ctx.font = '18px sans-serif';
    ctx.fillText(label + '   /   delay in minutes', 16, 28);
    for (let i = 0; i < 43; i++) {
      const delay = Math.round(26 + 19 * Math.sin((i + index * 10) / 5) + i % 12);
      ctx.fillStyle = delay > 43 ? '#ffc76a' : '#72b9ff';
      ctx.fillRect(16 + i * 16, 102 - delay, 11, delay);
    }
    return canvas.toDataURL().split(',')[1];
  }));
  await page.route('**/rail/pictures/*.png', route => route.fulfill({ body: Buffer.from(charts[route.request().url().endsWith('morning.png') ? 0 : 1], 'base64'), contentType: 'image/png' }));
  const author = { author_kind: 'person', author: 'Mira', created_at: '2026-12-21T10:00:00Z' };
  await openReview(page, { thread: { title: 'Check the winter timetable' }, entries: [
    { ...author, id: 'start', kind: 'request', job_id: 'run-1', body },
    { ...author, id: 'comment', kind: 'comment', body: '**Return** trip\n[Evening](#asset/A-14)' },
  ], jobs: [result({ reply: 'Updated the chart.\n![Preview](morning.png)' })] });
  await expect(page.locator('.ticket-story')).toContainText(body.split('\n')[0].replace(/^## /, ''));
}

for (const [kind, alt] of [['request', 'Morning'], ['comment', 'Evening'], ['result', 'Preview']]) {
  test(`inline picture in ${kind}`, async ({ page }) => {
    await open(page);
    const image = page.locator(`[data-kind=${kind}] img[alt="${alt}"]`);
    for (const width of [1440, 820, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await expect(image).toBeVisible();
      await image.scrollIntoViewIfNeeded();
      await expect.poll(() => image.evaluate(node => (node as HTMLImageElement).naturalWidth)).toBeGreaterThan(0);
      await image.click();
      await expect(page.getByRole('dialog', { name: alt })).toBeVisible();
      await page.keyboard.press('Escape');
    }
  });
}

test('ticket proof opens the picture and downloads the film @issue-1216', async ({ page }) => {
  const image = await page.evaluate(() => document.createElement('canvas').toDataURL().split(',')[1]);
  await page.route('**/proof/photo', route => route.fulfill({ contentType: 'image/png', body: Buffer.from(image, 'base64') }));
  await openReview(page, { jobs: [result({ reply: 'Checked.', proof: [
    { key: 'photo', caption: 'Phone', media_type: 'image/png' },
    { key: 'clip', caption: 'Video: Moving a card', media_type: 'video/webm' },
  ] })] });
  await expect(page.getByRole('link', { name: 'Video: Moving a card' })).toHaveAttribute('href', /\/proof\/clip$/);
  for (const width of [390, 820, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await page.getByRole('button', { name: 'Phone', exact: true }).click();
    await expect(page.getByRole('dialog', { name: 'Phone' })).toBeVisible();
    await page.keyboard.press('Escape');
  }
});

test('read and copy code; follow links without losing line breaks', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  await open(page);
  const story = page.locator('.ticket-story');
  await expect(story.getByRole('heading', { name: 'Northbound connections' })).toBeVisible();
  await expect(story.getByRole('table')).toBeVisible();
  await expect(story.getByRole('link', { name: 'A-72' })).toHaveAttribute('href', '#asset/A-72');
  await expect(story.getByRole('link', { name: '#35' })).toHaveAttribute('href', 'https://github.com/example/site/issues/35');
  await expect(story.getByRole('link', { name: /example.org/ })).toHaveAttribute('href', 'https://example.org/trains');
  await expect(page.locator('[data-kind=comment] strong')).toHaveText('Return');
  await expect(page.locator('[data-kind=comment] br')).toHaveCount(1);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(story.locator('pre span').first()).toHaveText('const');
  expect(await story.locator('pre').evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true);
  expect(await story.locator('pre code').evaluate(el => el.parentElement!.clientHeight)).toBeLessThanOrEqual(85);
  await story.getByRole('button', { name: 'Copy code' }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(description.split('```')[1].slice(3, -1));
});

for (const connected of [true, false]) {
  test(`issue without a pull request on a ${connected ? 'connected' : 'public-link'} project`, async ({ page }) => {
    const github = { alias: 'site', repository: 'garden/web' };
    const link = { alias: 'site', url: 'https://github.com/garden/web.git' };
    await page.route('**/ui/api/v1/github', route => route.fulfill({ json: { available: true, connected, projects: connected ? [github] : [] } }));
    await page.route('**/ui/api/v1/git/projects', route => route.fulfill({ json: { projects: connected ? [] : [link] } }));
    await openReview(page, { operator: true, jobs: [result({ pull_request: undefined, reply: 'See #35' })] });
    await expect(page.getByRole('link', { name: '#35', exact: true })).toHaveAttribute('href', 'https://github.com/garden/web/issues/35');
  });
}

test('note path keeps mentions and issue links in the same comment', async ({ page }) => {
  const assets = [{ kind: 'page', project: 'rail', file: 'plan.md', title: 'Train plan' }];
  await page.route('**/ui/api/v1/assets?*', route => route.fulfill({ json: { assets, incomplete: false } }));
  await openReview(page, { entries: [{ id: 'comment', kind: 'comment', author_kind: 'person', author: 'Mira', created_at: '2026-12-21T10:00:00Z',
    body: '@Sam see pages/plan.md and #35, pages/missing.md and A-72', mentions: [{ kind: 'person', id: 'sam', name: 'Sam' }] }] });
  const comment = page.locator('[data-kind=comment] .discussion-text');
  await expect(comment.getByRole('link', { name: 'Train plan' })).toBeVisible();
  await expect(comment.getByRole('link', { name: /@Sam/ })).toHaveAttribute('href', '#users/sam');
  await expect(comment.getByRole('link', { name: '#35' })).toHaveAttribute('href', 'https://github.com/example/site/issues/35');
  await expect(comment.getByRole('link', { name: 'A-72' })).toHaveAttribute('href', '#asset/A-72');
  await expect(comment).toContainText('pages/missing.md');
});

test('full ticket has room for a longer line', async ({ page }) => {
  await open(page);
  for (const width of [1440, 820, 390, 1920]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 1080 });
    if (width === 1920) await page.evaluate(hash => { location.hash = hash; }, `#request/${requestID}/page`);
    const story = page.locator('.ticket-story');
    await expect(story).toContainText(intro);
    expect(await story.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    if (width === 1920 && process.env.READ_SHOT) console.log('Text width:', await story.locator('p').first().evaluate(el => el.clientWidth));
    if (process.env.READ_SHOT) for (const colorScheme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme });
      await page.evaluate(() => document.fonts.ready);
      if (width === 390) await story.locator('img').last().scrollIntoViewIfNeeded();
      await page.screenshot({ path: `../bin/pictures/${process.env.READ_SHOT}-${width}-${colorScheme}.png`, animations: 'disabled' });
    }
  }
  expect(await page.locator('.ticket-story p').first().evaluate(el => el.clientWidth)).toBeGreaterThan(800);
});

test('unclosed log and missing assets stay inside the ticket', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const log = 'line ' + 'x'.repeat(100);
  const files: string[] = [];
  page.on('request', request => { if (request.url().includes('private.png')) files.push(request.url()); });
  await open(page, ['#ordinary', '*word', '![Missing](private.png)', '![Unknown](#asset/A-88)', '```', ...Array<string>(2000).fill(log)].join('\n'));
  const story = page.locator('.ticket-story');
  await expect(story.locator('pre')).toHaveText(Array<string>(2000).fill(log).join('\n'));
  await expect(story.getByRole('heading')).toHaveCount(0);
  await expect(story).toContainText('Missing');
  await expect(story).toContainText('Unknown');
  expect(await story.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  expect(files).toEqual([]);
});

test('only the project picture asks for its update time', async ({ page }) => {
  const time = '2026-12-18T13:30:00Z';
  const reads: string[] = [];
  await page.route('**/folder/notebooks/**/pages', route => {
    reads.push(new URL(route.request().url()).pathname);
    return route.fulfill({ json: { pages: [], pictures: [
      { file: 'morning.png', updated_at: '2026-12-19T09:00:00Z' },
      { file: 'evening.png', updated_at: time },
    ] } });
  });
  await page.route('**/ui/api/picture?*', route => route.fulfill({ path: 'public/favicon.png', contentType: 'image/png' }));
  await open(page, 'Maps\n![Local](evening.png)\n![Remote](https://github.com/user-attachments/assets/example)');
  const story = page.locator('.ticket-story');
  await story.getByRole('button', { name: 'Local' }).click();
  await expect(page.getByRole('dialog', { name: 'Local' }).locator('time')).toHaveAttribute('datetime', time);
  await page.keyboard.press('Escape');
  await story.getByRole('button', { name: 'Remote' }).click();
  const remote = page.getByRole('dialog', { name: 'Remote' });
  await expect(remote).toBeVisible();
  await expect(remote.locator('time')).toHaveCount(0);
  await page.keyboard.press('Escape');
  expect(reads).toEqual(['/ui/api/v1/folder/notebooks/rail/pages']);
});

test('GitHub picture uses only the dashboard', async ({ page }) => {
  const outside: string[] = [];
  await page.route('https://github.com/**', route => { outside.push(route.request().url()); return route.abort(); });
  const source = 'https://github.com/user-attachments/assets/example';
  const missing = 'https://raw.githubusercontent.com/example/site/main/missing.png';
  await page.route('**/ui/api/picture?*', route => new URL(route.request().url()).searchParams.get('url') === source
    ? route.fulfill({ path: 'public/favicon.png', contentType: 'image/png' }) : route.fulfill({ status: 404 }));
  await open(page, `Map\n![Journey](${source})\n![Other map](${missing})\n![Tracking](https://example.org/pixel.gif)`);
  await expect(page.locator('.ticket-story a.missing-picture')).toHaveAttribute('href', missing);
  await expect(page.locator('.ticket-story img')).toHaveCount(1);
  for (const width of [1440, 820, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const image = page.locator('img[alt=Journey]');
    await expect(image).toBeVisible();
    await image.click();
    await expect(page.getByRole('dialog', { name: 'Journey' })).toBeVisible();
    await page.keyboard.press('Escape');
  }
  expect(outside).toEqual([]);
});
