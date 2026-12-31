import { expect, test } from '@playwright/test';
import { readScreen } from '../journeys/record.js';

const style = '<style>:root{--ink:#1b2130;--accent:#3a55c4}body{margin:0;font:14px/20px sans-serif;color:var(--ink)}button{position:absolute;left:10px;top:20px;width:90px;height:30px;border:0;border-radius:7px;font-size:14px;color:#ffffff;background:var(--accent)}</style>';

test('a screen as text names each part with its size, place and colours', async ({ page }) => {
  await page.setContent(`${style}<title>Note</title><button class="primary">Approve</button>`);
  expect(await page.evaluate(readScreen)).toBe('# page "Note"\nbutton .primary "Approve" 90x30 at 10,20 14/400 rgb(255,255,255) on --accent r7');
});

test('a screen as text leaves out what nobody can see, and the words of a time', async ({ page }) => {
  await page.setContent(`${style}<title>Note</title><p hidden>Hidden</p><p style="opacity:0">Clear</p><p class="sr-only">Heard</p><time>3 minutes ago</time>`);
  const text = await page.evaluate(readScreen);
  expect(text).toContain('time "time"');
  expect(text).not.toMatch(/Hidden|Clear|Heard|minutes/);
});

test('a screen as text reads only the dialog on top', async ({ page }) => {
  await page.setContent(`${style}<p>Behind</p><dialog aria-label="Ticket"><p>In front</p></dialog><script>document.querySelector('dialog').showModal()</script>`);
  const text = await page.evaluate(readScreen);
  expect(text).toContain('# dialog "Ticket"');
  expect(text).toContain('In front');
  expect(text).not.toContain('Behind');
});
