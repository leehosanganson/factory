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

const maxHeadLines = 60;
// These two are the same as in internal/projectsfolder/page_type.go.
const headLine = /^(?:[\p{L}\p{N}_][\p{L}\p{N}_.-]*:(?:[ \t][^\n]*)?|[ \t]*-(?:[ \t][^\n]*)?|[ \t]+[^ \t][^\n]*|#[^\n]*|)$/u;
const typeLine = /^type:[ \t]+["']?([a-z]+)["']?$/i;
const bare = (line: string) => line.replace(/[ \t\r]+$/, '');

// splitHead splits a page into its head and its text, as SplitPageHead does on the server.
export function splitHead(page: string): [head: string, text: string] {
  const none: [string, string] = ['', page];
  let end = page.indexOf('\n') + 1;
  if (!end || bare(page.slice(0, end - 1)) !== '---') return none;
  let named = false;
  for (let count = 0; count < maxHeadLines; count++) {
    const stop = page.indexOf('\n', end);
    const line = bare(page.slice(end, stop < 0 ? undefined : stop));
    end = stop < 0 ? page.length : stop + 1;
    if (line === '---') return named ? [page.slice(0, end), page.slice(end)] : none;
    if (stop < 0 || !headLine.test(line)) return none;
    named ||= !line.startsWith('#') && line.includes(':');
  }
  return none;
}

// pageBody is a page's text without its head.
export const pageBody = (page: string) => splitHead(page)[1];

// pageType is the type a page names in its head, or "note".
export function pageType(page: string): PageType {
  for (const line of splitHead(page)[0].split('\n')) {
    const named = typeLine.exec(bare(line))?.[1].toLowerCase();
    if (named) return typeOf(named).value;
  }
  return 'note';
}

// typeHead is the start of a new page of a type. A note needs none.
export const typeHead = (type: PageType) => (type === 'note' ? '' : `---\ntype: ${type}\n---\n`);

// changeType is the smallest change that gives a page a type. Everything else in its head stays as it is, and a head
// that says only "note" goes.
export function changeType(page: string, type: PageType): { from: number; to: number; insert: string } {
  const [head] = splitHead(page);
  if (!head) return { from: 0, to: 0, insert: typeHead(type) };
  const line = /^type:[^\r\n]*/im.exec(head);
  const others = head.split('\n').slice(1).map(bare).filter((each) => each && each !== '---' && each !== (line && bare(line[0])));
  if (type === 'note' && !others.length) return { from: 0, to: head.length, insert: '' };
  if (line) return { from: line.index, to: line.index + line[0].length, insert: `type: ${type}` };
  const start = head.indexOf('\n') + 1;
  return { from: start, to: start, insert: `type: ${type}\n` };
}
