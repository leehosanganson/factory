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

type Heading = { level: number; title: string; from: number; to: number };

// headings are the page's ATX headings outside fenced code, in order.
function headings(text: string): Heading[] {
  const found: Heading[] = [];
  let fence = '';
  let offset = 0;
  for (const line of text.split('\n')) {
    const marker = fenceMarker(line);
    if (marker) {
      if (!fence) fence = marker;
      else if (line.trim().startsWith(fence)) fence = '';
    } else if (!fence) {
      const heading = atxHeading(line.replace(/\r$/, ''));
      if (heading) found.push({ ...heading, from: offset, to: offset + line.length });
    }
    offset += line.length + 1;
  }
  return found;
}

// sectionAt is the section that holds position pos: the last heading at or before it, or null before the first one.
export function sectionAt(text: string, pos: number): Section | null {
  const stack: Heading[] = [];
  let found: Section | null = null;
  for (const heading of headings(text)) {
    if (heading.from > pos) break;
    while (stack.length && stack[stack.length - 1].level >= heading.level) stack.pop();
    stack.push(heading);
    // A heading with no words cannot be named, so neither its section nor the ones under it can be a target.
    found = stack.every((entry) => entry.title) ? { path: stack.map((entry) => entry.title), from: heading.from, to: heading.to } : null;
  }
  return found;
}

// headingAbove is the words of the nearest heading at or before pos, or '' before the first one.
export function headingAbove(text: string, pos: number): string {
  return headings(text).filter((heading) => heading.from <= pos && heading.title).at(-1)?.title ?? '';
}

// sectionStart is where the section with these headings starts, or -1 when the page does not have it.
export function sectionStart(text: string, path: string[]): number {
  const words = path.join('\n');
  return headings(text).find((heading) => sectionAt(text, heading.from)?.path.join('\n') === words)?.from ?? -1;
}

// sectionSpan is the text of the section that holds pos, from its heading to the next heading at its level or above,
// or the text before the first heading. Blank space around it is left out, so it is empty when there is nothing in it.
export function sectionSpan(text: string, pos: number): { from: number; to: number } {
  const all = headings(text);
  const own = all.filter((heading) => heading.from <= pos).at(-1);
  let from = own?.from ?? 0;
  let to = all.find((heading) => heading.from > pos && (!own || heading.level <= own.level))?.from ?? text.length;
  while (to > from && /\s/.test(text[to - 1])) to--;
  while (from < to && /\s/.test(text[from])) from++;
  return { from, to };
}
