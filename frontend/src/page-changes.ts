export type Piece = { kind: 'same' | 'added' | 'removed'; text: string };
export type Change = { kind: 'context' | 'hidden'; text: string } | { kind: 'edit'; pieces: Piece[] };

// Longest common subsequence. Callers cap the grid before allocating it. The final
// pair lets the same loop handle changes after the last match.
function matches(a: string[], b: string[]) {
  const lengths = Array.from({ length: a.length + 1 }, () => new Uint16Array(b.length + 1));
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lengths[i][j] = a[i] === b[j] ? lengths[i + 1][j + 1] + 1 : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
  }
  const pairs: [number, number][] = [];
  let i = 0, j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) pairs.push([i++, j++]);
    else if (lengths[i + 1][j] >= lengths[i][j + 1]) i++;
    else j++;
  }
  pairs.push([a.length, b.length]);
  return pairs;
}

function whole(before: string, after: string): Change[] {
  const edits: Change[] = [];
  if (before) edits.push({ kind: 'edit', pieces: [{ kind: 'removed', text: before }] });
  if (after) edits.push({ kind: 'edit', pieces: [{ kind: 'added', text: after }] });
  return edits;
}

function words(text: string) {
  return text.match(/[\p{L}\p{M}\p{N}]+|\s+|./gu) ?? [];
}

function inline(before: string, after: string, budget: { cells: number }): Change[] {
  if (before.length + after.length > 4096 || /[|`[\]~]/.test(before + after)) return whole(before, after);
  // Keep formatting-only edits readable as a pair rather than scattered marks.
  if (before.replace(/[*_]/g, '') === after.replace(/[*_]/g, '')) return whole(before, after);
  const a = words(before), b = words(after);
  const cells = a.length * b.length;
  if (cells > budget.cells) return whole(before, after);
  budget.cells -= cells;
  const pairs = matches(a, b);
  // Spaces and punctuation alone don't make two paragraphs similar.
  const word = (s: string) => /[\p{L}\p{N}]/u.test(s);
  const shared = pairs.filter(([i]) => i < a.length && word(a[i])).length;
  if (!shared || shared * 2 < Math.max(a.filter(word).length, b.filter(word).length)) return whole(before, after);
  const pieces: Piece[] = [];
  let x = 0, y = 0;
  for (const [i, j] of pairs) {
    if (x < i) pieces.push({ kind: 'removed', text: a.slice(x, i).join('') });
    if (y < j) pieces.push({ kind: 'added', text: b.slice(y, j).join('') });
    if (i < a.length) {
      const last = pieces.at(-1);
      if (last?.kind === 'same') last.text += a[i];
      else pieces.push({ kind: 'same', text: a[i] });
    }
    x = i + 1;
    y = j + 1;
  }
  return pieces.length > 48 ? whole(before, after) : [{ kind: 'edit', pieces }];
}

function blocks(text: string) {
  const result: string[] = [];
  let current = '';
  let fence = '';
  for (const line of text.split(/\r?\n/)) {
    const mark = /^ {0,3}(`{3,}|~{3,})/.exec(line)?.[1];
    const single = /^(#{1,6}|[-*+]|\d{1,9}[.)]) /.test(line);
    if (!fence && (single || mark || !line.trim())) {
      if (current) result.push(current);
      current = '';
      if (!line.trim()) continue;
    }
    current += (current ? '\n' : '') + line;
    if (!fence && mark) fence = mark;
    else if (fence ? mark?.startsWith(fence) : single) {
      result.push(current);
      current = fence = '';
    }
    if (result.length > 1000) break;
  }
  if (current) result.push(current);
  return result;
}

export function pageChanges(before: string, after: string): Change[] {
  if (before === after) return [];
  const a = blocks(before), b = blocks(after);
  // Bound both grids and the number of elements rendered, even on a 256 KB page.
  if (a.length > 1000 || b.length > 1000) return whole(before, after);
  const budget = { cells: 250000 };
  const changes: Change[] = [];
  let x = 0, y = 0;
  for (const [i, j] of matches(a, b)) {
    while (x < i && y < j) changes.push(...inline(a[x++], b[y++], budget));
    while (x < i) changes.push(...whole(a[x++], ''));
    while (y < j) changes.push(...whole('', b[y++]));
    if (i < a.length) changes.push({ kind: 'context', text: a[i] });
    x = i + 1;
    y = j + 1;
  }
  // Splitting into paragraphs can hide a change to blank lines.
  if (!changes.some(change => change.kind === 'edit')) return whole(before, after);
  const result: Change[] = [];
  for (const [i, change] of changes.entries()) {
    if (change.kind === 'edit' || changes[i - 1]?.kind === 'edit' || changes[i + 1]?.kind === 'edit') result.push(change);
    else {
      const last = result.at(-1);
      if (last?.kind === 'hidden') last.text += '\n\n' + change.text;
      else result.push({ kind: 'hidden', text: change.text });
    }
  }
  return result;
}
