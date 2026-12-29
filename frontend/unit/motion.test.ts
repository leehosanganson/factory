import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { suite, test } from 'node:test';

// motion.ts asks the browser for reduced motion when it loads.
Object.assign(globalThis, { matchMedia: () => ({ matches: false, addEventListener() {} }), document: { hidden: false, addEventListener() {} } });
const { closesBy, ease, lengths, settling, Tracker } = await import('../src/motion.ts');

suite('settling', () => {
  test('starts at the offset, ends at rest and never passes it without a throw', () => {
    const way = settling(200, 0);
    assert.equal(way[0], 200);
    assert.equal(way.at(-1), 0);
    way.forEach((left, i) => assert.ok(i === 0 || left <= way[i - 1] && left >= 0));
  });
  test('goes on with the speed of the hand first', () => {
    assert.ok(settling(100, 2)[1] > 100);
    assert.ok(settling(100, -2)[1] < settling(100, 0)[1]);
  });
  test('stays short, also after a hard throw', () => {
    for (const speed of [-20, 0, 20]) assert.ok(settling(1500, speed).length <= 22);
  });
});

suite('Tracker', () => {
  test('measures the last moments, in pixels per millisecond', () => {
    const hand = new Tracker();
    for (const [at, y] of [[0, 0], [200, 10], [216, 26], [232, 42]]) hand.add(0, y, at);
    assert.deepEqual(hand.speed(240), { x: 0, y: 1 });
  });
  test('a hand that stopped, or moved once, has no speed', () => {
    const hand = new Tracker();
    assert.deepEqual(hand.speed(0), { x: 0, y: 0 });
    hand.add(0, 0, 0);
    hand.add(0, 50, 4);
    assert.deepEqual(hand.speed(5), { x: 0, y: 0 });
    hand.add(0, 60, 20);
    assert.deepEqual(hand.speed(300), { x: 0, y: 0 });
  });
});

test('a sheet closes when it is pulled far or thrown down, and not when the hand goes up again', () => {
  assert.deepEqual([closesBy(60, 0), closesBy(20, .8), closesBy(20, .1), closesBy(5, 3), closesBy(200, -.5)], [true, true, false, false, false]);
});

test('the lengths and the easing are those of the style sheet', () => {
  const css = readFileSync(new URL('../src/styles/base.css', import.meta.url), 'utf8');
  const token = (name: string) => css.match(new RegExp(`--${name}: ([^;]+);`))?.[1];
  for (const [name, length] of Object.entries(lengths)) assert.equal(token(name), `${length}ms`);
  assert.equal(token('ease'), ease);
});
