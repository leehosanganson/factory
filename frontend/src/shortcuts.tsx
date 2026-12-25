export const shortcuts = {
  'New request': 'C',
  'Move a card': 'Shift ↑ ↓',
  'Start a Todo card': 'Shift →',
  'Set priority': 'P',
  'Edit labels': 'L',
  'Undo last action': 'Z',
  'Command menu': 'Ctrl / ⌘ K',
  'Keyboard shortcuts': '?',
  'Close a panel': 'Esc',
};

export const editorShortcuts = {
  Save: 'Ctrl / ⌘ S',
  Bold: 'Ctrl / ⌘ B',
  Italic: 'Ctrl / ⌘ I',
  'Find in a note': 'Ctrl / ⌘ F',
  'Instruct in a live session': 'Ctrl / ⌘ Shift Enter',
};

const keysByAction = new Map(Object.entries({ ...shortcuts, ...editorShortcuts }));

export function Kbd({ action }: { action: string }) {
  const keys = keysByAction.get(action);
  return keys ? <kbd>{keys}</kbd> : null;
}
