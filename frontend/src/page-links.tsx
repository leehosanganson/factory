import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { notebookCall, type PageInfo, type PageList } from './notebook-api';
import { notebookPageHref } from './notebook-links';

// Links between the pages of a notebook. A link is ordinary Markdown with the page's file as its address, such as
// [Budget](budget.md): it works in any Markdown app and in the notebook's zip, and keeps working when a page's title
// changes, which [[Budget]] would not.

// PageTitles maps a notebook's page files to their titles. complete is false when the server listed only some of them.
export type PageTitles = { titles: Map<string, string>; complete: boolean };
export type PageLinkFacts = { name: string; pages: PageTitles | null };

// linkedPage is the file of the notebook page an address names, or null for any other address. The name is checked again
// once it is decoded, so an encoded slash or colon cannot name anything but a page beside this one.
export function linkedPage(address: string): string | null {
  const file = /^(?:\.\/)?([^/\\?#:]+\.md)(?:#.*)?$/i.exec(address)?.[1];
  if (!file) return null;
  try {
    const name = decodeURIComponent(file);
    return /^[^./\\?#:\p{Cc}][^/\\?#:\p{Cc}]*$/u.test(name) ? name : null;
  } catch {
    return null;
  }
}

// pageLink is the Markdown of a link to a page. A label cannot hold square brackets.
export function pageLink(page: { file: string; title: string }): string {
  const label = (page.title || page.file).replace(/\[/g, '(').replace(/\]/g, ')').replace(/\s+/g, ' ').trim().slice(0, 200);
  return `[${label}](${encodeURIComponent(page.file)})`;
}

// isMissing is true when the notebook is known not to have the page. While the list is loading, or is only a part, a
// link is never called missing.
export function isMissing(pages: PageTitles | null, file: string): boolean {
  return !!pages && pages.complete && !pages.titles.has(file);
}

const hasPageLink = (text: string) => /\]\((?:\.\/)?[^()\s/]+\.md(?:#[^()\s]*)?\)/i.test(text);

// usePages is the notebook's page list, read once text links to a page, and again on load.
export function usePages(name: string, text: string) {
  const [list, setList] = useState<PageInfo[] | null>(null);
  const [complete, setComplete] = useState(false);
  const load = useCallback(() => {
    // A list that cannot be read only leaves links unmarked and the menu closed.
    notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`).then((answer) => {
      setList(answer.pages);
      // A skipped file is there, though it cannot be shown.
      setComplete(!answer.truncated && !answer.skipped.length);
    }).catch(() => {});
  }, [name]);
  const wanted = useMemo(() => hasPageLink(text), [text]);
  useEffect(() => {
    if (wanted) load();
  }, [wanted, load]);
  const pages = useMemo<PageTitles | null>(() => list && { titles: new Map(list.map((page) => [page.file, page.title])), complete }, [list, complete]);
  return { list, pages, load };
}

const PageLinkContext = createContext<PageLinkFacts | null>(null);

// PageLinks makes the page links in rendered Markdown under it work, as links between this notebook's pages.
export function PageLinks({ name, pages, children }: PageLinkFacts & { children: ReactNode }) {
  const facts = useMemo(() => ({ name, pages }), [name, pages]);
  return <PageLinkContext value={facts}>{children}</PageLinkContext>;
}

// LoadedPageLinks is PageLinks for a screen that has no page list of its own. text is the Markdown it shows.
export function LoadedPageLinks({ name, text, children }: { name: string; text: string; children: ReactNode }) {
  return <PageLinks name={name} pages={usePages(name, text).pages}>{children}</PageLinks>;
}

// PageAnchor is a link to a page, or its words and address where the text does not belong to a notebook.
export function PageAnchor({ file, address, children }: { file: string; address: string; children: ReactNode }) {
  const facts = useContext(PageLinkContext);
  if (!facts) return <>{children} ({address})</>;
  const missing = isMissing(facts.pages, file);
  return (
    <a href={notebookPageHref(facts.name, file)} className={missing ? 'is-missing-page' : undefined} title={missing ? 'Missing page' : undefined}>
      {children}{missing && <span className="sr-only"> (missing page)</span>}
    </a>
  );
}
