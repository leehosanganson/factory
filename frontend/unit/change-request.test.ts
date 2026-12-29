import assert from 'node:assert/strict';
import test from 'node:test';
import { changeRequest } from '../src/change-request.ts';

test('the link to the changes starts with its own words, then says which change and where it goes', () => {
  assert.equal(changeRequest('github').review(3), 'Review changes, pull request #3');
  assert.equal(changeRequest('github').review(3, 'main'), 'Review changes, pull request #3 into main');
  assert.equal(changeRequest('gitlab').review(16, 'release'), 'Review changes, merge request !16 into release');
  assert.equal(changeRequest().review(3), 'Review changes, pull request #3');
});
