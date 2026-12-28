import { expect, test } from './fixture.js';

test('unsteady on purpose, to see that the check finds it', () => {
  expect(Math.random()).toBeLessThan(0.6);
});
