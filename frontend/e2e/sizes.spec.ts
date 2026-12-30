import { expect, test } from './fixture.js';
import { expectGap, expectSizes } from './sizes.js';

test('Measured sizes accept a right part and refuse a wrong one', async ({ page }) => {
  test.setTimeout(60000);
  await page.setContent(`<style>* { margin: 0; box-sizing: border-box } div { width: 40px; height: 20px } @keyframes grow { from { width: 10px } to { width: 30px } }</style>
    <div id="round" style="border-radius: 10px; padding: 4px 8px; font-size: 15px"></div>
    <div id="percent" style="border-radius: 50%"></div>
    <div id="one" style="border-radius: 10px 0 0 0"></div>
    <div id="column" style="display: flex; flex-direction: column; gap: 20px 4px"></div>
    <div id="scaled" style="transform: scale(.5); font-size: 15px"></div>
    <div id="hidden" style="visibility: hidden; font-size: 15px"></div>
    <div id="grows" style="animation: grow 1s linear forwards"></div>
    <section style="position: absolute; top: 300px; left: 0"><div id="a"></div>
      <div id="below" style="position: absolute; top: 28px"></div>
      <div id="diagonal" style="position: absolute; top: 26px; left: 48px"></div>
      <div id="overlap" style="position: absolute; top: 19px"></div></section>`);
  const at = (id: string) => page.locator(`#${id}`);
  await expectSizes(at('grows'), { width: 30 });
  await expectSizes(at('round'), { width: 40, height: 20, radius: 10, padding: [4, 8, 4, 8], text: 15 });
  await expectSizes(at('column'), { gap: 20 });
  await expectGap(at('a'), at('below'), 8);
  const wrong: [string, () => Promise<void>][] = [
    ['two pixels off', () => expectSizes(at('round'), { height: 18 })],
    ['one side', () => expectSizes(at('round'), { padding: [4, 8, 4, 4] })],
    ['corner that is not round', () => expectSizes(at('percent'), { radius: 20 })],
    ['only one corner', () => expectSizes(at('one'), { radius: 10 })],
    ['space in the other direction', () => expectSizes(at('column'), { gap: 4 })],
    ['scaled', () => expectSizes(at('scaled'), { text: 15 })],
    ['hidden', () => expectSizes(at('hidden'), { text: 15 })],
    ['diagonal', () => expectGap(at('a'), at('diagonal'), 8)],
    ['overlap', () => expectGap(at('a'), at('overlap'), 0)],
    ['wrong space', () => expectGap(at('a'), at('below'), 6)],
  ];
  // Together, because each one waits its full time.
  const results = await Promise.all(wrong.map(([name, check]) => check().then(() => `${name}: accepted`, () => `${name}: refused`)));
  expect(results).toEqual(wrong.map(([name]) => `${name}: refused`));
  await at('grows').evaluate(element => { element.style.animation = 'none'; element.getBoundingClientRect(); element.style.animation = 'grow 1s linear forwards'; });
  expect(await expectSizes(at('grows'), { width: 20 }).then(() => 'accepted', () => 'refused')).toBe('refused');
});
