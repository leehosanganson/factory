import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { follow, noteNews, orderedReads } from './asset-news';
import { useLinkedAssets } from './asset-data';
import { AssetLinks, type AssetMap } from './asset-links';
import { notebookCall, type PageInfo, type PageList } from './notebook-api';
import { notebookPageHref } from './notebook-links';

// Links between the pages of a notebook. A link is ordinary Markdown with the page's file as its address, such as
// [Budget](budget.md): it works in any Markdown app and in the notebook's zip, and keeps working when a page's title
// changes, which [[Budget]] would not.

// PageTitles maps a notebook's page files to their titles. complete is false when the server listed only some of them.
export type PageTitles = { titles: Map<string, string>; complete: boolean };
export type PageLinkFacts = { name: string; pages: PageTitles | null };

// isMissing is true when the notebook is known not to have the page. While the list is loading, or is only a part, a
// link is never called missing.
export function isMissing(pages: PageTitles | null, file: string): boolean {
  return !!pages && pages.complete && !pages.titles.has(file);
}

const hasPageLink = (text: string) => /\]\(<?(?:\.\/)?[^\n/]{1,700}?\.md[)>#]/i.test(text);

// usePages is the notebook's page list, read once text links to a page, and again on load.
export function usePages(name: string, text: string, needDates = false) {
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
    if (wanted || needDates) load();
  }, [wanted, needDates, load]);
  const pages = useMemo<PageTitles | null>(() => list && { titles: new Map(list.map((page) => [page.file, page.title])), complete }, [list, complete]);
  return { list, pages, load };
}

// Only the open picture needs a date. A review may be showing an unsaved picture with the
// same filename, so it must not use the notebook's date.
export function usePictureTime(name: string | undefined, file: string | undefined, enabled: boolean) {
  const [time, setTime] = useState<string>();
  useEffect(() => {
    if (!enabled || !name || !file) return;
    const start = orderedReads();
    const request = new AbortController();
    const load = async () => {
      const current = start(name);
      const { pictures } = await notebookCall<PageList>(`/${encodeURIComponent(name)}/pages`, 'GET', '', undefined, undefined, request.signal);
      if (current() && !request.signal.aborted) setTime(pictures?.find(picture => picture.file === file)?.updated_at);
    };
    void load().catch(() => {});
    const stop = follow(noteNews, async names => { if (!names || names.includes(name)) await load(); });
    return () => { stop(); request.abort(); };
  }, [name, file, enabled]);
  return time;
}

export const PageLinkContext = createContext<PageLinkFacts | null>(null);
// Under LinkWords a link to a page is only its words: nothing in a preview can be pressed.
export const LinkWords = createContext(false);

// PageLinks makes the page links in rendered Markdown under it work, as links between this notebook's pages.
export function PageLinks({ name, pages, assets, children }: PageLinkFacts & { assets?: AssetMap; children: ReactNode }) {
  const facts = useMemo(() => ({ name, pages }), [name, pages]);
  return <PageLinkContext value={facts}>{assets ? <AssetLinks value={assets}>{children}</AssetLinks> : children}</PageLinkContext>;
}

// LoadedPageLinks is PageLinks for a screen that has no page list of its own. text is the Markdown it shows.
export function LoadedPageLinks({ name, text, children }: { name: string; text: string; children: ReactNode }) {
  return <PageLinks name={name} pages={usePages(name, text).pages} assets={useLinkedAssets(text)}>{children}</PageLinks>;
}

// PageAnchor is a link to a page, or its words and address where the text does not belong to a notebook.
export function PageAnchor({ file, address, children }: { file: string; address: string; children: ReactNode }) {
  const facts = useContext(PageLinkContext);
  if (useContext(LinkWords)) return <>{children || file}</>;
  if (!facts) return children ? <>{children} ({address})</> : <>{address}</>;
  const missing = isMissing(facts.pages, file);
  return (
    <a href={notebookPageHref(facts.name, file)} className={missing ? 'is-missing-page' : undefined} title={missing ? 'Missing page' : undefined}>
      {children || file}{missing && <span className="sr-only"> (missing page)</span>}
    </a>
  );
}
