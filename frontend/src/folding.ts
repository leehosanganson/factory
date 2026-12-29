type Store = { getItem(key: string): string | null | undefined; setItem(key: string, value: string): void };

// Accessing localStorage itself can throw. Keep a failed write through page and ticket changes.
export function foldChoice(part: 'sidebar' | 'ticket', store?: Store) {
  const key = `factory.fold.${part}`;
  let unsaved: boolean | undefined;
  return {
    key,
    read() {
      if (unsaved !== undefined) return unsaved;
      try { return (store ?? localStorage).getItem(key) === '1'; } catch { return false; }
    },
    save(folded: boolean) {
      try {
        (store ?? localStorage).setItem(key, folded ? '1' : '0');
        unsaved = undefined;
      } catch { unsaved = folded; }
    },
  };
}
