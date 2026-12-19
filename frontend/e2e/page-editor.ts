import { expect } from '@playwright/test';
import type { Locator } from '@playwright/test';

// Helpers for the notebook page editor, a CodeMirror editor whose contenteditable has the "Page text" label. Its
// hidden Markdown marks are not in the DOM text, so the text and selection are read from the editor itself.
// CodeMirror keeps its view on the content element's tile; the version is pinned in package.json.
type View = {
  state: { doc: { toString(): string }; selection: { main: { from: number; to: number } } };
  dispatch(spec: { selection?: { anchor: number; head: number }; changes?: { from: number; to: number; insert: string } }): void;
  focus(): void;
};
type Content = HTMLElement & { cmTile?: { root?: { view?: View } } };

// pageValue is the editor's Markdown text.
export function pageValue(editor: Locator) {
  return editor.evaluate((node) => (node as Content).cmTile!.root!.view!.state.doc.toString());
}

// expectPageValue waits until the editor holds exactly this text, or text matching the pattern.
export async function expectPageValue(editor: Locator, expected: string | RegExp) {
  await expect.poll(() => pageValue(editor)).toEqual(typeof expected === 'string' ? expected : expect.stringMatching(expected));
}

// selectPageText focuses the editor and selects the first occurrence of words, or from start to end when given numbers.
export async function selectPageText(editor: Locator, words: string | [number, number]) {
  await editor.evaluate((node, target) => {
    const view = (node as Content).cmTile!.root!.view!;
    const text = view.state.doc.toString();
    const [anchor, head] = typeof target === 'string' ? [text.indexOf(target), text.indexOf(target) + target.length] : target;
    if (anchor < 0) throw new Error(`"${target}" is not in the page text`);
    view.focus();
    view.dispatch({ selection: { anchor, head } });
  }, words);
}

// selectedPageText is the text the editor has selected.
export function selectedPageText(editor: Locator) {
  return editor.evaluate((node) => {
    const { state } = (node as Content).cmTile!.root!.view!;
    return state.doc.toString().slice(state.selection.main.from, state.selection.main.to);
  });
}

// placePageCursor puts the cursor at the end of the text, or at an offset.
export async function placePageCursor(editor: Locator, at?: number) {
  await editor.evaluate((node, offset) => {
    const view = (node as Content).cmTile!.root!.view!;
    const position = offset ?? view.state.doc.toString().length;
    view.focus();
    view.dispatch({ selection: { anchor: position, head: position } });
  }, at);
}

// setPageText replaces the editor's whole text as one edit, as a paste over a full selection would.
export async function setPageText(editor: Locator, text: string) {
  await editor.evaluate((node, value) => {
    const view = (node as Content).cmTile!.root!.view!;
    view.focus();
    view.dispatch({ changes: { from: 0, to: view.state.doc.toString().length, insert: value } });
  }, text);
}
