import { expect, type Locator } from './fixture.js';

// Sizes in pixels, as the table "Sizes" of an issue names them. Leave out the width of a text: its words decide it.
export type Sizes = { width?: number; height?: number; padding?: [top: number, right: number, bottom: number, left: number]; gap?: number; radius?: number; text?: number };

const near = (actual: number, wanted: number) => Math.abs(actual - wanted) <= 1 ? wanted : Math.round(actual * 10) / 10;

// expectSizes measures one part in the running app. One pixel more or less is rounding. A failure lists every wrong size at once.
export async function expectSizes(part: Locator, wanted: Sizes) {
  await expect(part, `${part} is on the page once`).toHaveCount(1);
  await expect.poll(async () => {
    const real = await part.evaluate(element => {
      const box = element.getBoundingClientRect();
      const style = getComputedStyle(element);
      const px = (value: string) => parseFloat(value) || 0;
      return { width: box.width, height: box.height, gap: px(style.columnGap), radius: px(style.borderTopLeftRadius) * (style.borderTopLeftRadius.includes('%') ? box.width / 100 : 1), text: px(style.fontSize),
        padding: [style.paddingTop, style.paddingRight, style.paddingBottom, style.paddingLeft].map(px) };
    });
    return Object.fromEntries(Object.entries(wanted).map(([name, value]) => {
      const actual = real[name as keyof Sizes];
      return [name, Array.isArray(value) ? value.map((side, i) => near((actual as number[])[i], side)) : near(actual as number, value)];
    }));
  }, { message: `Sizes of ${part}` }).toEqual(wanted);
}

// expectGap measures the free space between two parts, side by side or one above the other.
export async function expectGap(first: Locator, second: Locator, wanted: number) {
  await expect.poll(async () => {
    const [a, b] = [await first.boundingBox(), await second.boundingBox()];
    if (!a || !b) return 'not visible';
    return near(Math.max(b.x - a.x - a.width, b.y - a.y - a.height), wanted);
  }, { message: `Space between ${first} and ${second}` }).toBe(wanted);
}
