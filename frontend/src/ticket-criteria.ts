export type Criterion = {
  id: string; text: string; revision: number; checked: boolean;
  checked_by?: { id: string; name: string; kind: 'agent' | 'person' }; checked_at?: string;
};
export type Place = { above?: string; below?: string };
export type CriterionChange = { remove: string } | { line: Criterion; place?: Place };
export const criteriaLimit = 30;

export function criterionLines(value: string) {
  return value.split(/[\r\n\v\f\u0085\u2028\u2029]/).map(line => line.trim()).filter(Boolean);
}

export function criteriaError(lines: string[], existing = 0) {
  if (existing + lines.length > criteriaLimit) return 'Keep up to 30 criteria.';
  if (lines.some(text => [...text].length > 500)) return 'Use up to 500 characters per line.';
  return '';
}

export function position(rows: Criterion[], from: number, to: number): Place | undefined {
  if (from === to || !rows[to] || !rows[from]) return;
  return from > to ? { above: rows[to].id } : { below: rows[to].id };
}

// Keep a successful write visible until a fresh detail read supplies the whole list.
export function applyCriterion(rows: Criterion[], change: CriterionChange) {
  if ('remove' in change) return rows.filter(row => row.id !== change.remove);
  const { line, place } = change;
  if (!place) return rows.map(row => row.id === line.id && row.revision <= line.revision ? line : row);
  const next = rows.filter(row => row.id !== line.id);
  const at = next.findIndex(row => row.id === (place.above ?? place.below));
  next.splice(at < 0 ? next.length : at + Number(!!place.below), 0, line);
  return next;
}
