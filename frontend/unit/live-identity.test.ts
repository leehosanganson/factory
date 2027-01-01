import assert from 'node:assert/strict';
import test from 'node:test';
import { sameNote } from '../src/live/identity.ts';

const shown = { identity: 'A-7', file: 'plan.md', epoch: 'e1', text: '' };

for (const [which, identity, wanted] of [['same', 'A-7', 'same'], ['other', 'x-A-7', 'other'], ['missing', undefined, 'unknown'], ['empty', '', 'unknown']] as const) {
  for (const file of ['plan.md', 'kitchen.md']) {
    for (const epoch of ['e1', 'e2']) {
      for (const text of ['', 'Other words']) {
        test(`${which} identity, ${file}, epoch ${epoch}, text "${text}": ${wanted}`, () => {
          const opened = { identity, file, epoch, text };
          assert.equal(sameNote(shown, opened), wanted);
        });
      }
    }
  }
}

test('a tab that knows no identity itself follows no note', () => {
  assert.equal(sameNote({ identity: '' }, { identity: '' }), 'unknown');
  assert.equal(sameNote({}, shown), 'unknown');
});
