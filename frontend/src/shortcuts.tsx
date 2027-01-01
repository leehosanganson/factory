export const shortcuts = {
  'New ticket': 'C',
  'Submit new ticket': 'Ctrl / ⌘ Enter',
  'Move a card': 'Shift ↑ ↓',
  'Start a Todo card': 'Shift →',
  'Set priority': 'P',
  'Edit labels': 'L',
  'Undo last action': 'Z',
  'Command menu': 'Ctrl / ⌘ K',
  'Fold sidebar': '[',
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

// These work while the focus is on the canvas of a project.
export const canvasShortcuts = {
  'Move the canvas': '← ↑ ↓ →',
  'Move a card on the canvas': 'Shift ← ↑ ↓ →',
  'Zoom in': '+',
  'Zoom out': '-',
  'Show everything': '0',
};

const keysByAction = new Map(Object.entries({ ...shortcuts, 'Open sidebar': shortcuts['Fold sidebar'], ...editorShortcuts, ...canvasShortcuts }));

export function Kbd({ action }: { action: string }) {
  const keys = keysByAction.get(action);
  return keys ? <kbd>{keys}</kbd> : null;
}
