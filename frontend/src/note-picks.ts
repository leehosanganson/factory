import { fenceClose, fenceLine, quoteLine, tableEnd, tableStart } from './markdown-lines.ts';

export type Pick = 'keep' | 'drop' | 'mine' | 'agent';
export type Picks = Record<string, Pick>;
type Subject<T = unknown> = { id: string; seen: string; choice: boolean; status?: string; current?: T | null; occupied?: T };
type Decision = { id: string; seen: string; pick: Pick };
export type Receipt = { kept: boolean; decisions: Decision[] };

export function takenName<T>(page: Subject<T>) {
  return page.occupied ?? (page.status === 'added' ? page.current : null);
}

export function acceptAll(pages: Subject[]): Picks {
  return Object.fromEntries(pages.filter(page => !page.choice).map(page => [page.id, 'keep']));
}

export function decisions(pages: Subject[], picks: Picks): Decision[] | undefined {
  if (!pages.length) return;
  const result: Decision[] = [];
  for (const page of pages) {
    const { id, seen, choice } = page;
    const pick = picks[id];
    if (choice ? pick !== 'mine' && (pick !== 'agent' || takenName(page)) : pick !== 'keep' && pick !== 'drop') return;
    result.push({ id, seen, pick });
  }
  return result;
}

export function reloadPicks(previous: Subject[], picks: Picks, pages: Subject[], changed: string[]): Picks {
  const seen = new Map(previous.map(page => [page.id, page.seen]));
  const reset = new Set(changed);
  return Object.fromEntries(pages.filter(page => {
    const pick = picks[page.id];
    return pick && !reset.has(page.id) && seen.get(page.id) === page.seen && !(pick === 'agent' && takenName(page));
  }).map(({ id }) => [id, picks[id]]));
}

// Trim shared lines before comparing words. Keep Markdown intact for the review renderer.
export function changedLines(current: string, combined: string) {
  const a = current.split('\n'), b = combined.split('\n');
  let start = 0, end = 0;
  while (start < a.length && a[start] === b[start]) start++;
  while (end < Math.min(a.length, b.length) - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  if (start === a.length && start === b.length) return { before: '', after: '' };
  for (const lines of [a, b]) {
    for (let i = 0; i < lines.length - end;) {
      const fence = fenceLine.exec(lines[i]);
      let quoted = i;
      while (quoted < lines.length && quoteLine.test(lines[quoted])) quoted++;
      const next = quoted > i ? quoted : fence ? fenceClose(lines, i, fence[1]) + 1 : tableStart(lines, i) ? tableEnd(lines, i) : i + 1;
      if (next > start) {
        start = Math.min(start, i);
        end = Math.min(end, Math.max(0, lines.length - next));
      }
      i = next;
    }
  }
  return { before: a.slice(start, a.length - end).join('\n'), after: b.slice(start, b.length - end).join('\n') };
}

// The server publishes a picture that any link in the note names, also one that the screen does not draw, such as a
// link with a title. Look for the name itself, so that no picture is kept unseen.
export function namesPicture(text: string, file: string) {
  const plain = text.replace(/(?:%[0-9a-f]{2})+/gi, code => {
    try { return decodeURIComponent(code); } catch { return code; }
  }).normalize('NFC');
  for (let at = plain.indexOf(file); at >= 0; at = plain.indexOf(file, at + 1)) {
    if ('(</ \t'.includes(plain[at - 1] ?? ' ')) return true;
  }
  return false;
}

type Run = { kind: 'same' | 'added' | 'removed'; text: string };

// For plain prose, match unchanged words even between edits. Bound the table for long notes;
// larger edits and markup use the same before/after blocks as a folder review.
export function wordChanges(before: string, after: string): Run[] | undefined {
  if (!before || !after || /[^\p{L}\p{M}\p{N}\s.,;:!?“”'’"()-]/u.test(before + after)) return;
  const words = (text: string) => text.match(/[\p{L}\p{M}\p{N}]+|\s+|./gu) ?? [];
  const a = words(before), b = words(after);
  const width = b.length + 1;
  if ((a.length + 1) * width > 250_000) return;
  const lengths = new Uint16Array((a.length + 1) * width);
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      const k = i * width + j;
      lengths[k] = a[i] === b[j] ? lengths[k + width + 1] + 1 : Math.max(lengths[k + width], lengths[k + 1]);
    }
  }
  const runs: Run[] = [];
  function append(kind: Run['kind'], text: string) {
    const last = runs.at(-1);
    if (last?.kind === kind) last.text += text;
    else runs.push({ kind, text });
  }
  for (let i = 0, j = 0; i < a.length || j < b.length;) {
    const k = i * width + j;
    if (a[i] === b[j]) { append('same', a[i++]); j++; }
    else if (j === b.length || i < a.length && lengths[k + width] >= lengths[k + 1]) append('removed', a[i++]);
    else append('added', b[j++]);
  }
  return runs;
}
