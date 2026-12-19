// Sections of a page's Markdown, read as the server reads them for a delegation's section target
// (findSection in internal/api/livedelegations.go): ATX headings outside fenced code, each section running to the next
// heading at its level or above, named by the headings from the top level down to its own.

export type Section = {
  // path lists the headings from the top level down to this section's own heading.
  path: string[];
  // from and to are where the heading line starts and ends in the text.
  from: number;
  to: number;
};

function fenceMarker(line: string): string {
  const trimmed = line.replace(/^ +/, '');
  if (line.length - trimmed.length > 3) return '';
  return ['```', '~~~'].find((marker) => trimmed.startsWith(marker)) ?? '';
}

function atxHeading(line: string): { level: number; title: string } | null {
  const trimmed = line.replace(/^ +/, '');
  if (line.length - trimmed.length > 3) return null;
  let level = 0;
  while (level < trimmed.length && trimmed[level] === '#') level++;
  if (level === 0 || level > 6 || (level < trimmed.length && trimmed[level] !== ' ' && trimmed[level] !== '\t')) return null;
  let title = trimmed.slice(level).trim();
  const stripped = title.replace(/#+$/, '');
  if (stripped !== title && (stripped === '' || stripped.endsWith(' '))) title = stripped.trim();
  return { level, title };
}

// sectionAt is the section that holds position pos: the last heading at or before it, or null before the first one.
export function sectionAt(text: string, pos: number): Section | null {
  const stack: { level: number; title: string }[] = [];
  let fence = '';
  let found: Section | null = null;
  let offset = 0;
  for (const line of text.split('\n')) {
    if (offset > pos) break;
    const marker = fenceMarker(line);
    if (marker) {
      if (!fence) fence = marker;
      else if (line.trim().startsWith(fence)) fence = '';
    } else if (!fence) {
      const heading = atxHeading(line.replace(/\r$/, ''));
      if (heading) {
        while (stack.length && stack[stack.length - 1].level >= heading.level) stack.pop();
        stack.push(heading);
        // A heading with no words cannot be named, so neither its section nor the ones under it can be a target.
        found = stack.every((entry) => entry.title) ? { path: stack.map((entry) => entry.title), from: offset, to: offset + line.length } : null;
      }
    }
    offset += line.length + 1;
  }
  return found;
}
