import assert from 'node:assert/strict';
import { test } from 'node:test';
import { compare, typedValues } from './typed-values.mjs';

const seen = (css, file = 'styles/board.css') => typedValues(file, css).map(one => `${one.line} ${one.kind} ${one.value}`);

test('each kind of typed value is found with its line', () => {
  assert.deepEqual(seen(`.a:hover { gap: 6px var(--space-2);
  margin: -.5rem auto 0; }
.b { font: 600 15px/1.2 var(--font-ui); border-top-left-radius: 3px; & i { font-size: .8rem } }
.c { box-shadow: 0 1px 2px #0002; color: rgb(1 2 3) }
@media (max-width: 640px) and (hover: hover) { .d { padding-inline: calc(100% - 10px) } }`), [
    '5 window 640px', '1 space 6px', '2 space -.5rem', '3 text 15px', '3 corner 3px', '3 text .8rem',
    '4 colour #0002', '4 shadow 0 1px 2px #0002', '4 colour rgb(1 2 3)', '5 space 10px',
  ]);
});

test('window widths, sums and colour words are read as they are written', () => {
  assert.deepEqual(seen('@custom-media --compact (width < 713px);\n@media (width < 640px) and (height < 480px) { .a { font-size: calc(100% / 2 + 8px) } }\n@media (400px <= width) { .b { background: white; border: 1px solid var(--white) } }'), [
    '1 window 713px', '2 window 640px', '3 window 400px', '2 text 8px', '3 colour white',
  ]);
});

test('names, fine lines, shares, comments, words and pictures are not typed values', () => {
  assert.deepEqual(seen(`/* padding: 6px; */ .a { padding: var(--space-2) 1px 2px 0; border-radius: 50%; box-shadow: var(--shadow); width: 300px; margin: .5em;
  background: url(data:image/svg+xml;fill=#fff;padding:9px); content: "margin: 9px;"; font: var(--type-body); --own-gap: 6px }`), []);
});

test('base.css and print.css may type colours, other files may not, also not under a new name', () => {
  assert.deepEqual(seen(':root { --a: #fff }', 'styles/base.css'), []);
  assert.deepEqual(seen('p { color: #000 }', 'styles/print.css'), []);
  assert.deepEqual(seen('.a { --own: #fff }'), ['1 colour #fff']);
});

test('one value more, another value, a new file and a value less are all named', () => {
  const two = typedValues('a.css', '.a { gap: 6px }\n.b { gap: 6px }');
  assert.deepEqual(compare({ 'a.css': { 'space 6px': 2 } }, { 'a.css': two }), { more: [], fewer: [] });
  assert.deepEqual(compare({ 'a.css': { 'space 6px': 1 } }, { 'a.css': two }).more, ['a.css:1,2 space 6px: 2, allowed 1']);
  assert.deepEqual(compare({}, { 'a.css': two }).more, ['a.css:1,2 space 6px: 2, allowed 0']);
  assert.deepEqual(compare({ 'a.css': { 'space 6px': 2, 'space 7px': 1 } }, { 'a.css': two }).fewer, ['a.css space 7px: 0, not 1']);
});
