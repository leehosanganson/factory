import assert from 'node:assert/strict';
import test from 'node:test';
import { criterionLines, criteriaError, applyCriterion, position } from '../src/ticket-criteria.ts';

test('paste keeps words and other scripts, not blank lines; limits count Unicode characters', () => {
  const lines = criterionLines('  Hello \r\n\n 你好\u2028مرحبا ');
  assert.deepEqual(lines, ['Hello', '你好', 'مرحبا']);
  assert.equal(criteriaError([]), '');
  assert.equal(criteriaError(['🌱'.repeat(500)]), '');
  assert.match(criteriaError(['x'.repeat(501)]), /500/);
  assert.equal(criteriaError(lines, 27), '');
  assert.match(criteriaError(lines, 28), /30/);
});

test('moves name a neighbour; a removed line can return to its old place', () => {
  const rows = ['a', 'b', 'c'].map(id => ({ id, text: id, checked: false, revision: 1 }));
  assert.deepEqual(position(rows, 2, 0), { above: 'a' });
  assert.deepEqual(position(rows, 0, 2), { below: 'c' });
  assert.equal(position(rows, 0, -1), undefined);
  const moved = applyCriterion(rows, { line: rows[2], place: { above: 'a' } });
  assert.deepEqual(moved.map(row => row.id), ['c', 'a', 'b']);
  const left = applyCriterion(rows, { remove: 'b' });
  assert.deepEqual(applyCriterion(left, { line: rows[1], place: { below: 'a' } }), rows);
  assert.deepEqual(applyCriterion(left, { line: rows[1] }), left);
});
