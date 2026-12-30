import assert from 'node:assert/strict';
import test from 'node:test';
import { changeRequest } from '../src/change-request.ts';

test('a missing correction is not a missing pull request', () => {
  assert.equal(changeRequest('github').missing('change_missing'), 'The pull request does not include this change.');
  assert.equal(changeRequest('github').missing('missing'), 'No pull request found on GitHub');
  assert.equal(changeRequest('gitlab').missing('missing'), 'No merge request found on GitLab');
});

test('the link to the changes starts with its own words, then says which change and where it goes', () => {
  assert.equal(changeRequest('github').review(3), 'Review changes, pull request #3');
  assert.equal(changeRequest('github').review(3, 'main'), 'Review changes, pull request #3 into main');
  assert.equal(changeRequest('gitlab').review(16, 'release'), 'Review changes, merge request !16 into release');
  assert.equal(changeRequest().review(3), 'Review changes, pull request #3');
});
