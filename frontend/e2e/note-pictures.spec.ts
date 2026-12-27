import { expect, test } from './fixture.js';
import { insertStep, openEditor, title } from './editor-page.js';
import { LiveMock } from './live-mock.js';
import { expectPageValue, placePageCursor, selectPageText } from './page-editor.js';
import { expectNoHorizontalScroll } from './notebook-screens.js';
import type { Locator } from '@playwright/test';

const gif = 'R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==';
const path = '**/house-plan/pictures';
const mark = '![Oak](Oak%202.gif)';

async function send(editor: Locator, method: 'paste' | 'drop', bytes = gif) {
  await editor.evaluate((node, { method, bytes }) => {
    const data = new DataTransfer();
    data.items.add(new File([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))], 'Oak.gif', { type: 'image/gif' }));
    const rect = node.getBoundingClientRect();
    node.dispatchEvent(method === 'paste' ? new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })
      : new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true, clientX: rect.left + 1, clientY: rect.top + 10 }));
  }, { method, bytes });
}

for (const width of [1280, 390]) {
  test('local picture, missing mark and safe links at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const body = 'Plan\n' + mark + '\n![Sink](Lost.png)\n![Tiles](https://example.org/a.png)\n![Other](..%2Fother.png)\n![Dot](/outside.jpg)\n![X](data:image/png,x)\n![Y](blob:x)\n';
    const { editor } = await openEditor(page, body);
    const fetched: string[] = [];
    await page.route(path + '/*', route => {
      const file = route.request().url().split('/').pop()!;
      fetched.push(file);
      return route.fulfill({ status: file === 'Lost.png' ? 404 : 200, body: file === 'Lost.png' ? '' : Buffer.from(gif, 'base64'), contentType: 'image/gif' });
    });
    await page.reload();
    const picture = editor.getByRole('button', { name: 'Oak' });
    await expect(picture).toBeVisible();
    await expect.poll(() => picture.evaluate(node => getComputedStyle(node, '::after').content)).toContain('Oak');
    await picture.click();
    await expect(page.getByRole('dialog', { name: 'Oak' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await placePageCursor(editor, 6);
    await expect(editor).toContainText(mark);
    await placePageCursor(editor);
    await expect(editor.getByRole('link', { name: 'Tiles' })).toHaveAttribute('href', 'https://example.org/a.png');
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await page.getByRole('button', { name: 'Preview', exact: true }).click();
    const preview = page.getByRole('region', { name: 'Preview', exact: true });
    await expect(preview.getByAltText('Oak')).toBeVisible();
    await expect(preview.getByText('Sink', { exact: true })).toBeVisible();
    await expect(preview.getByRole('link', { name: 'Tiles' })).toHaveAttribute('href', 'https://example.org/a.png');
    await preview.getByRole('button', { name: 'Oak' }).press('Enter');
    await expect(page.getByRole('dialog', { name: 'Oak' })).toBeVisible();
    await page.keyboard.press('Escape');
    expect([...new Set(fetched)].sort()).toEqual(['Lost.png', 'Oak%202.gif']);
    await expectNoHorizontalScroll(page);
  });
}

test('paste is local until saved; edits on either side keep their places', async ({ page }) => {
  const body = 'Plan\n';
  const live = new LiveMock(title + body);
  const { editor } = await openEditor(page, body, live);
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await page.route(path, async route => {
    expect(route.request().postDataJSON()).toMatchObject({ file: 'Picture.gif', data: gif, done: true, offset: 0, upload: expect.stringMatching(/^[a-f0-9]{32}$/) });
    expect(route.request().headers()['x-csrf-token']).toBeTruthy();
    await wait;
    await route.fulfill({ json: { file: 'Picture 2.gif', size: 34 } });
  });
  await placePageCursor(editor);
  await send(editor, 'paste');
  await expect(editor.getByRole('progressbar')).toBeVisible();
  await page.keyboard.type('After');
  await expect.poll(() => live.text).toBe(title + body + 'After');
  live.remote(insertStep(live.text.length, title.length, 'New '));
  await expectPageValue(editor, 'New Plan\nAfter');
  release();
  await expect.poll(() => live.text).toBe(title + 'New Plan\n![Picture](Picture%202.gif)\nAfter');
  await expect(editor.getByRole('progressbar')).toHaveCount(0);
});

test('text copied from an office program is pasted as text, without the picture that comes with it', async ({ page }) => {
  const { editor } = await openEditor(page, 'Plan\n');
  let uploads = 0;
  await page.route(path, route => { uploads++; return route.fulfill({ json: { file: 'Picture.gif', size: 34 } }); });
  await placePageCursor(editor);
  await editor.evaluate((node, bytes) => {
    const data = new DataTransfer();
    data.setData('text/html', '<table><tr><td>Oak</td></tr></table>');
    data.setData('text/plain', 'Oak');
    data.items.add(new File([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))], 'image.gif', { type: 'image/gif' }));
    node.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
  }, gif);
  await expectPageValue(editor, 'Plan\nOak');
  expect(uploads).toBe(0);
});

test('drop inserts at the pointer, not the caret', async ({ page }) => {
  const { editor } = await openEditor(page, 'Plan');
  await page.route(path, route => route.fulfill({ json: { file: 'Oak 2.gif', size: 34 } }));
  await placePageCursor(editor);
  await send(editor, 'drop');
  await expectPageValue(editor, mark + '\nPlan');
});

test('copy keeps Markdown, paste ignores external HTML and Delete removes only the picture', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write']);
  const body = 'Plan\n' + mark + '\n';
  const { editor } = await openEditor(page, body);
  await page.route(path + '/*', route => route.fulfill({ body: Buffer.from(gif, 'base64'), contentType: 'image/gif' }));
  await page.reload();
  await selectPageText(editor, mark);
  await page.keyboard.press('Control+c');
  await placePageCursor(editor);
  await page.keyboard.press('Control+v');
  await expectPageValue(editor, body + mark);
  const urls: string[] = [];
  page.on('request', req => { if (req.url().includes('example.org')) urls.push(req.url()); });
  await editor.evaluate(node => {
    const data = new DataTransfer();
    data.setData('text/html', '<img src="https://example.org/a.png">room');
    data.setData('text/plain', 'room');
    node.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
  });
  await expectPageValue(editor, body + mark + 'room');
  await placePageCursor(editor, 0);
  const pictures = editor.getByRole('button', { name: 'Oak' });
  await expect(pictures).toHaveCount(2);
  await pictures.first().press('Enter');
  await expect(page.getByRole('dialog', { name: 'Oak' })).toBeVisible();
  await page.keyboard.press('Escape');
  await pictures.first().press('Delete');
  await expectPageValue(editor, 'Plan\n\n' + mark + 'room');
  expect(urls).toEqual([]);
});

test('a failed picture says why at its place and can be tried again or removed', async ({ page }) => {
  const { editor } = await openEditor(page, 'Plan\n');
  let full = true, count = 0;
  await page.route(path, route => {
    count++;
    return full ? route.fulfill({ status: 409, json: { error: { code: 'notebook_full', message: 'Notebook is full.' } } })
      : route.fulfill({ json: { file: 'Picture.gif', size: 34 } });
  });
  await placePageCursor(editor);
  await send(editor, 'paste');
  const failed = editor.getByRole('group', { name: 'Picture' });
  await expect(failed).toContainText('Notebook is full.');
  await expect(editor.getByRole('progressbar')).toHaveCount(0);
  await expect.poll(() => count).toBe(2); // rejected piece and abort
  await page.keyboard.type('After');
  await expectPageValue(editor, 'Plan\nAfter');
  full = false;
  await failed.getByRole('button', { name: 'Try again' }).click();
  await expectPageValue(editor, 'Plan\n![Picture](Picture.gif)\nAfter');
  await expect(failed).toHaveCount(0);
  count = 0;
  await send(editor, 'paste', Buffer.from('<svg/>').toString('base64'));
  const wrong = editor.getByRole('group', { name: 'Oak.gif' });
  await expect(wrong).toContainText('Choose a PNG, JPEG, WebP or GIF.');
  await expect(wrong.getByRole('button', { name: 'Try again' })).toHaveCount(0);
  await wrong.getByRole('button', { name: 'Remove' }).click();
  await expect(wrong).toHaveCount(0);
  await expect(editor).toBeFocused();
  await expectPageValue(editor, 'Plan\n![Picture](Picture.gif)\nAfter');
  expect(count).toBe(0);
});

test('the insert menu follows its line when a picture above it loads', async ({ page }) => {
  const { editor } = await openEditor(page, mark + '\n\n');
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  const tall = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = canvas.height = 480;
    return canvas.toDataURL().split(',')[1];
  });
  await page.route(path + '/*', async route => {
    await wait;
    await route.fulfill({ body: Buffer.from(tall, 'base64'), contentType: 'image/png' });
  });
  await page.reload();
  await placePageCursor(editor);
  await page.keyboard.type('/pic');
  const menu = page.getByRole('listbox', { name: 'Insert' });
  const line = editor.locator('.cm-line', { hasText: '/pic' });
  await expect(menu).toBeVisible();
  const before = (await line.boundingBox())!.y;
  release();
  await expect.poll(async () => Math.abs((await line.boundingBox())!.y - before)).toBeGreaterThan(40);
  await expect.poll(async () => {
    const [at, box] = [(await line.boundingBox())!, (await menu.boundingBox())!];
    return Math.min(Math.abs(box.y - at.y - at.height), Math.abs(at.y - box.y - box.height));
  }).toBeLessThan(16);
});

test('leaving while a picture is sent asks first, and staying adds the picture', async ({ page }) => {
  const live = new LiveMock(title + 'Plan');
  const { editor } = await openEditor(page, 'Plan', live);
  let release!: () => void;
  const wait = new Promise<void>(resolve => { release = resolve; });
  await page.route(path, async route => {
    await wait;
    await route.fulfill({ json: { file: 'Picture.gif', size: 34 } });
  });
  await placePageCursor(editor);
  await send(editor, 'paste');
  await expect(editor.getByRole('progressbar')).toBeVisible();
  await page.getByRole('link', { name: 'Back to pages' }).click();
  const leave = page.getByRole('dialog', { name: 'Leave this page?', exact: true });
  await expect(leave).toContainText('The picture is still being added.');
  await leave.getByRole('button', { name: 'Cancel', exact: true }).click();
  release();
  await expect.poll(() => live.text).toBe(title + 'Plan\n![Picture](Picture.gif)\n');
  // Nothing is lost any more, so the page can be left at once.
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await expect(editor).toHaveCount(0);
  await expect(leave).toHaveCount(0);
});

test('leaving before a reply aborts the upload without writing a link', async ({ page }) => {
  const live = new LiveMock(title + 'Plan');
  const { editor } = await openEditor(page, 'Plan', live);
  let aborted = false;
  await page.route(path, route => {
    if (!route.request().postDataJSON().abort) return;
    aborted = true;
    return route.fulfill({ json: {} });
  });
  await send(editor, 'paste');
  await expect(editor.getByRole('progressbar')).toBeVisible();
  await page.getByRole('link', { name: 'Back to pages' }).click();
  await page.getByRole('dialog', { name: 'Leave this page?', exact: true }).getByRole('button', { name: 'Leave', exact: true }).click();
  await expect.poll(() => aborted).toBe(true);
  expect(live.text).toBe(title + 'Plan');
});

for (const width of [1280, 390]) {
  test('pictures wait until near the screen, fit the column and open larger at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await openEditor(page, 'Plan\n\n' + 'Another room\n\n'.repeat(200) + '![Floor](Floor.png)');
    const bytes = await page.evaluate(() => {
      const canvas = document.createElement('canvas');
      canvas.width = 2000;
      canvas.height = 1000;
      return canvas.toDataURL().split(',')[1];
    });
    let loads = 0;
    await page.route(path + '/Floor.png', route => {
      loads++;
      return route.fulfill({ body: Buffer.from(bytes, 'base64'), contentType: 'image/png' });
    });
    await page.getByRole('button', { name: 'Page options', exact: true }).click();
    await page.getByRole('button', { name: 'Preview', exact: true }).click();
    const preview = page.getByRole('region', { name: 'Preview', exact: true });
    const image = preview.getByAltText('Floor');
    await expect(image).toHaveAttribute('loading', 'lazy');
    expect(loads).toBe(0);
    await image.scrollIntoViewIfNeeded();
    await expect(image).toHaveJSProperty('naturalWidth', 2000);
    const box = (await image.boundingBox())!;
    expect(box.width).toBeLessThanOrEqual((await preview.boundingBox())!.width);
    await expectNoHorizontalScroll(page);
    await image.click();
    const large = page.getByRole('dialog').getByAltText('Floor');
    await expect(large).toHaveJSProperty('naturalWidth', 2000);
    expect((await large.boundingBox())!.width).toBeGreaterThan(box.width);
    await page.keyboard.press('Escape');
    await expect(large).toHaveCount(0);
  });

  test('Picture picks several, strips metadata, preserves PNG and scales photos at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const { editor } = await openEditor(page, 'Plan\n');
    const uploaded: Record<string, Buffer> = {};
    await page.route(path, route => {
      const { file, offset, data } = route.request().postDataJSON();
      const bytes = Buffer.from(data, 'base64');
      expect(bytes.length).toBeLessThanOrEqual(256 * 1024);
      expect(offset).toBe(uploaded[file]?.length ?? 0);
      uploaded[file] = Buffer.concat([uploaded[file] ?? Buffer.alloc(0), bytes]);
      return route.fulfill({ json: { file, size: uploaded[file].length } });
    });
    const pictures = await page.evaluate(() => ['png', 'jpeg', 'webp'].map(kind => {
      const canvas = document.createElement('canvas');
      canvas.width = kind === 'jpeg' ? 3200 : 160;
      canvas.height = kind === 'webp' ? 3200 : kind === 'jpeg' ? 320 : 160;
      const ctx = canvas.getContext('2d')!;
      const pixels = ctx.createImageData(canvas.width, canvas.height);
      for (let i = 0; i < pixels.data.length; i++) pixels.data[i] = i % 4 === 3 ? 255 : Math.random() * 256;
      ctx.putImageData(pixels, 0, 0);
      return canvas.toDataURL('image/' + kind, 1).split(',')[1];
    }));
    const choice = page.waitForEvent('filechooser');
    await placePageCursor(editor);
    await page.keyboard.type('/pic');
    await expect(page.getByRole('option', { name: 'Picture', selected: true })).toBeVisible();
    if (width === 390) await page.getByRole('option', { name: 'Picture' }).click();
    else await page.keyboard.press('Enter');
    const picker = await choice;
    expect(picker.isMultiple()).toBe(true);
    await picker.setFiles(pictures.map((picture, i) => ({
      name: ['My plan.png', 'West.jpg', 'Tall.webp'][i], mimeType: 'image/png',
      buffer: Buffer.concat([Buffer.from(picture, 'base64'), Buffer.from('GPS: home')]),
    })));
    await expectPageValue(editor, 'Plan\n![My plan](My%20plan.png)\n![West](West.jpg)\n![Tall](Tall.webp)\n');
    expect(Object.keys(uploaded)).toEqual(['My plan.png', 'West.jpg', 'Tall.webp']);
    expect(uploaded['West.jpg'].length).toBeGreaterThan(256 * 1024);
    expect(uploaded['My plan.png'].subarray(1, 4).toString()).toBe('PNG');
    for (const [name, data] of Object.entries(uploaded)) {
      expect(data.includes('GPS: home')).toBe(false);
      const size = await page.evaluate(async bytes => {
        const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(bytes), c => c.charCodeAt(0))]));
        return [bitmap.width, bitmap.height];
      }, data.toString('base64'));
      expect(size).toEqual(name === 'West.jpg' ? [2560, 256] : name === 'Tall.webp' ? [128, 2560] : [160, 160]);
    }
    await expectNoHorizontalScroll(page);
  });
}
