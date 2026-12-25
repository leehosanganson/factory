// The types a written page can have. Factory fixes them, and a page that names none of them is a note. A page's type is
// kept in the page itself, in a head of a few lines between two lines of three dashes, so it goes wherever the page goes.
export const pageTypes = [
  { value: 'note', name: 'Note', many: 'Notes', icon: 'page' },
  { value: 'decision', name: 'Decision', many: 'Decisions', icon: 'decision' },
  { value: 'research', name: 'Research', many: 'Research', icon: 'research' },
] as const;
export type PageType = (typeof pageTypes)[number]['value'];

// typeOf is what the screen shows for a page's type. A server that does not know types sends none.
export const typeOf = (type?: string) => pageTypes.find(({ value }) => value === type) ?? pageTypes[0];

// The head is read as in internal/projectsfolder/page_type.go. The line that ends it counts too.
const maxHeadLines = 60;
const headLine = /^(?:[\p{L}\p{N}_][\p{L}\p{N}_.-]*:(?:[ \t][^\n]*)?|[ \t]*-(?:[ \t][^\n]*)?|[ \t]+[^ \t][^\n]*|#[^\n]*|)$/u;
const typeLine = /^[Tt][Yy][Pp][Ee]:(?:[ \t]+["']?([A-Za-z]+)["']?$)?/;
const bare = (line: string) => line.replace(/[ \t\r]+$/, '');

type Head = {
  size: number;
  type: PageType;
  // from and to are where the line with the type is, and alone is true when the head says nothing else.
  from: number;
  to: number;
  alone: boolean;
};

// readHead reads the few lines between two lines of three dashes at the very start of a page. They are its head only
// when the first type they name is one of Factory's. Everything else is text of the page, so nothing a person wrote
// between two dividers goes out of sight.
function readHead(page: string): Head | null {
  let at = page.indexOf('\n') + 1;
  if (!at || bare(page.slice(0, at - 1)) !== '---') return null;
  let typed: { name: string; from: number; to: number } | undefined;
  let alone = true;
  for (let count = 0; count < maxHeadLines; count++) {
    const stop = page.indexOf('\n', at);
    const line = bare(page.slice(at, stop < 0 ? undefined : stop));
    if (line === '---') {
      const type = pageTypes.find(({ value }) => value === typed?.name)?.value;
      return typed && type ? { size: stop < 0 ? page.length : stop + 1, type, from: typed.from, to: typed.to, alone } : null;
    }
    if (stop < 0 || !headLine.test(line)) return null;
    const named = typed ? null : typeLine.exec(line);
    if (named) typed = { name: (named[1] ?? '').toLowerCase(), from: at, to: at + line.length };
    else if (line) alone = false;
    at = stop + 1;
  }
  return null;
}

// splitHead splits a page into its head and its text.
export function splitHead(page: string): [head: string, text: string] {
  const size = readHead(page)?.size ?? 0;
  return [page.slice(0, size), page.slice(size)];
}

// pageBody is a page's text without its head.
export const pageBody = (page: string) => splitHead(page)[1];

// pageType is the type a page names in its head, or "note".
export const pageType = (page: string): PageType => readHead(page)?.type ?? 'note';

// typeHead is the start of a new page of a type. A note needs none.
export const typeHead = (type: PageType) => (type === 'note' ? '' : `---\ntype: ${type}\n---\n`);

// changeType is the smallest change that gives a page a type. Everything else in its head stays as it is, and a head
// that says only "note" goes, unless the text under it would then be read as a head.
export function changeType(page: string, type: PageType): { from: number; to: number; insert: string } {
  const head = readHead(page);
  if (!head) return { from: 0, to: 0, insert: typeHead(type) };
  if (type === 'note' && head.alone && !readHead(page.slice(head.size))) return { from: 0, to: head.size, insert: '' };
  return { from: head.from, to: head.to, insert: `type: ${type}` };
}
