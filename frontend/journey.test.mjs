import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { differences, refusal, screensOf } from './journey.mjs';
import { backgroundSteps, shorten } from './journeys/record.ts';

const screens = '# Write a note\nphone, 412x839\n\n## I open the note\npresses "Note"\npicture 01.png\n# page "Note"\nbutton "Keep" 60x44\n\n## I wait\nsame screen\n';

test('the same journey has no differences', () => assert.deepEqual(differences(screens, screens), []));

test('a difference stands under its step, and the number of a picture is none', () => {
  const after = screens.replace('"Keep" 60x44', '"Approve" 80x44').replace('01.png', '02.png');
  assert.deepEqual(differences(screens, after), ['## I open the note', '- button "Keep" 60x44', '+ button "Approve" 80x44']);
});

test('a step that is gone or new is named', () => {
  assert.deepEqual(differences(screens, screens.replace('\n## I wait\nsame screen\n', '')), ['## I open the note', '- ## I wait', '- same screen']);
});

test('a step without a new screen keeps the picture before it', () => {
  assert.deepEqual(screensOf(screens), [
    { step: 'I open the note', presses: '"Note"', picture: '01.png', same: false },
    { step: 'I wait', presses: '', picture: '01.png', same: true },
  ]);
});

test('folders with other files and folders inside each other are refused', () => {
  const root = mkdtempSync(join(tmpdir(), 'journey-'));
  try {
    for (const one of ['a/phone', 'b/phone']) { mkdirSync(join(root, one), { recursive: true }); writeFileSync(join(root, one, 'screens.md'), ''); }
    symlinkSync(join(root, 'a'), join(root, 'link'));
    assert.equal(refusal(join(root, 'a'), join(root, 'b')), undefined);
    for (const other of ['a', 'a/phone', 'link']) assert.match(refusal(join(root, 'a'), join(root, other)), /two separate/);
    assert.match(refusal(join(root, 'a/phone'), join(root, 'a')), /two separate/);
    writeFileSync(join(root, 'a/phone/letter.txt'), '');
    assert.match(refusal(join(root, 'a')), /holds other files/);
  } finally { rmSync(root, { recursive: true }); }
});

test('steps of the background are counted, also when there are none', () => {
  assert.equal(backgroundSteps('Feature: A\n  Background:\n    Given one\n    # When not\n    And two\n\n  @phone\n  Scenario: B\n    When three\n'), 2);
  assert.equal(backgroundSteps('Feature: A\n  Scenario: B\n    When three\n'), 0);
});

test('a film leaves out quiet time and the middle of a long wait', () => {
  assert.deepEqual(shorten([0, 1, 11], 12, [0]), [1, 1.2, 1]);
  const moving = Array.from({ length: 200 }, (_, n) => n / 10), seconds = shorten(moving, 20, [0]);
  assert.ok(Math.abs(seconds.reduce((sum, one) => sum + one, 0) - 6) < 0.001);
  assert.ok(seconds[0] > 0 && seconds[199] > 0, 'the start and the end stay');
});
