import { expect, type Locator } from './fixture.js';

// Sizes in pixels, as the table "Sizes" of an issue names them. Leave out the width of a text: its words decide it.
// gap is the space between the children, in the direction in which they stand.
export type Sizes = { width?: number; height?: number; padding?: [top: number, right: number, bottom: number, left: number]; gap?: number; radius?: number; text?: number };

const near = (actual: number, wanted: number) => Math.abs(actual - wanted) <= 1 ? wanted : Math.round(actual * 10) / 10;

// A part that still moves could have the right size for one moment.
const moving = (part: Locator) => part.evaluate(element => element.ownerDocument.getAnimations()
  .some(animation => animation.playState === 'running' && animation.effect?.getComputedTiming().endTime !== Infinity));

// expectSizes measures one part in the running app. One pixel more or less is rounding. A failure lists every wrong size at once.
export async function expectSizes(part: Locator, wanted: Sizes) {
  await expect(part).toBeVisible();
  await expect.poll(async () => {
    if (await moving(part)) return 'still moving';
    const real = await part.evaluate(element => {
      const box = element.getBoundingClientRect();
      const style = getComputedStyle(element);
      const px = (value: string) => parseFloat(value) || 0;
      if (element instanceof HTMLElement && Math.abs(box.width - element.offsetWidth) > 1) return 'scaled or turned: its sizes cannot be compared';
      // A corner has one or two values, across and down.
      const corners = [style.borderTopLeftRadius, style.borderTopRightRadius, style.borderBottomRightRadius, style.borderBottomLeftRadius]
        .flatMap(corner => { const [across, down = across] = corner.split(' '); return [[across, box.width], [down, box.height]] as [string, number][]; })
        .map(([value, side]) => value.endsWith('%') ? px(value) * side / 100 : px(value));
      const down = style.display.includes('flex') && style.flexDirection.startsWith('column');
      return { width: box.width, height: box.height, gap: px(down ? style.rowGap : style.columnGap), corners, text: px(style.fontSize),
        padding: [style.paddingTop, style.paddingRight, style.paddingBottom, style.paddingLeft].map(px) };
    });
    if (typeof real === 'string') return real;
    return Object.fromEntries(Object.entries(wanted).map(([name, value]) => {
      if (name === 'radius') {
        const corners = real.corners.map(corner => near(corner, value as number));
        return [name, corners.every(corner => corner === value) ? value : corners];
      }
      const actual = real[name as Exclude<keyof Sizes, 'radius'>];
      return [name, Array.isArray(value) ? value.map((side, i) => near((actual as number[])[i], side)) : near(actual as number, value)];
    }));
  }, { message: `Sizes of ${part}` }).toEqual(wanted);
}

// expectGap measures the free space between two parts: the second stands beside or below the first.
export async function expectGap(first: Locator, second: Locator, wanted: number) {
  await expect(first).toBeVisible();
  await expect(second).toBeVisible();
  await expect.poll(async () => {
    if (await moving(first)) return 'still moving';
    const [a, b] = [await first.boundingBox(), await second.boundingBox()];
    if (!a || !b) return 'not visible';
    const across = b.x - a.x - a.width, down = b.y - a.y - a.height;
    // Half a pixel is rounding; more is an overlap.
    if (across > -0.5 && down > -0.5 && across + down > 1) return `not in one row or column: ${across} across, ${down} down`;
    const space = Math.max(across, down);
    return space < -0.5 ? `overlap or wrong order: ${space}` : near(space, wanted);
  }, { message: `Space between ${first} and ${second}` }).toBe(wanted);
}
