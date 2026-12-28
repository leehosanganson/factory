import { test } from 'node:test';
import { expect } from '@playwright/test';
import { formatPage } from '../src/page-format.ts';
import type { FormatAction } from '../src/page-format.ts';

// formatPage's edits on plain text, for the selections a person can make in the page editor.
function apply(text: string, start: number, end: number, action: FormatAction) {
  const edit = formatPage(text, start, end, action);
  const next = text.slice(0, edit.from) + edit.insert + text.slice(edit.to);
  return { next, selected: next.slice(edit.selectStart, edit.selectEnd) };
}

test('Bold at the start and at the end of the text wraps only the selection', () => {
  expect(apply('kitchen plan', 0, 7, 'bold')).toEqual({ next: '**kitchen** plan', selected: 'kitchen' });
  expect(apply('kitchen plan', 8, 12, 'italic')).toEqual({ next: 'kitchen *plan*', selected: 'plan' });
});

test('Bold leaves a trailing line break outside the marks', () => {
  expect(apply('kitchen\nplan', 0, 8, 'bold').next).toBe('**kitchen**\nplan');
});

test('a list on a selection that ends just after a line break leaves the next line alone', () => {
  expect(apply('one\ntwo\nthree', 0, 8, 'bullet').next).toBe('- one\n- two\nthree');
});

test('a numbered list skips blank lines inside the selection and keeps them', () => {
  expect(apply('one\n\ntwo', 0, 8, 'numbered').next).toBe('1. one\n\n2. two');
});

test('an empty line gets a selected placeholder', () => {
  expect(apply('one\n\ntwo', 4, 4, 'checklist')).toEqual({ next: 'one\n- [ ] Checklist item\ntwo', selected: 'Checklist item' });
  expect(apply('', 0, 0, 'heading')).toEqual({ next: '# Heading', selected: 'Heading' });
});

test('several blank lines keep their count when a list starts on them', () => {
  expect(apply('a\n\n\n\nb', 2, 4, 'bullet').next).toBe('a\n- List item\n\n\nb');
});

test('Heading marks only the first line with words and does not mark it twice', () => {
  expect(apply('\nkitchen\nplan', 0, 13, 'heading').next).toBe('\n# kitchen\nplan');
  expect(apply('# kitchen', 0, 9, 'heading').next).toBe('# kitchen');
});

test('Link selects the address after selected words, and the label when nothing is selected', () => {
  expect(apply('see quote', 4, 9, 'link')).toEqual({ next: 'see [quote](https://)', selected: 'https://' });
  expect(apply('see ', 4, 4, 'link')).toEqual({ next: 'see [link text](https://)', selected: 'link text' });
});
