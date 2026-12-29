import { useEffect, useRef, useState } from 'react';
import { follow, noteNews } from './asset-news';
import { NotebookError, type PageInfo, type PageList, type PageRead } from './notebook-api';
import { readQueue } from './read-queue';
import { notebookLoad, notebookLoadsAtOnce } from './resource-loads';

// One queue across cards. Wait for a slot before starting the read's timeout.
const queued = readQueue();
export const previewLoad = <T>(path: string, signal: AbortSignal, limit = notebookLoadsAtOnce) =>
  queued(() => notebookLoad<T>(path, signal), limit, signal);

export const unavailable = 'Notes unavailable.';
type Book = { pages?: PageInfo[]; pictures?: NonNullable<PageList['pictures']>; error?: string; pending?: boolean };

async function readBook(alias: string, signal: AbortSignal): Promise<Book> {
  try {
    const { pages, pictures } = await previewLoad<PageList>(`/${encodeURIComponent(alias)}/pages?links=true`, signal);
    if (Array.isArray(pages)) return { pages, pictures };
  } catch (error) {
    if (error instanceof NotebookError && error.code === 'not_found') return { error: 'Not available' };
  }
  return { error: unavailable };
}

// A notebook that cannot be read now keeps the pages it showed. One the person may no longer open does not.
const keepPages = (answer: Book, before?: Book): Book => answer.error === unavailable ? { ...answer, pages: before?.pages, pictures: before?.pictures } : answer;

// Publish fast answers together so the grid doesn't shuffle once per notebook. A slow
// notebook must not hold up the others, and refresh failures keep the last good cards.
export function useProjectPages(aliases: string[], version: number) {
  const key = JSON.stringify(aliases);
  const [books, setBooks] = useState(new Map<string, Book>());
  const controller = useRef<AbortController | null>(null);
  useEffect(() => {
    const request = new AbortController();
    controller.current = request;
    const { signal } = request;
    const names: string[] = JSON.parse(key);
    const answers = new Map<string, Book>();
    let timer: number | undefined;
    function publish() {
      window.clearTimeout(timer);
      timer = undefined;
      if (signal.aborted || !answers.size) return;
      const batch = new Map(answers);
      answers.clear();
      setBooks(previous => {
        const next = new Map(previous);
        for (const [alias, result] of batch) {
          next.set(alias, keepPages(result, previous.get(alias)));
        }
        return next;
      });
    }
    setBooks(previous => new Map([...previous].filter(([alias]) => names.includes(alias))));
    void Promise.all(names.map(async alias => {
      const answer = await readBook(alias, signal);
      if (signal.aborted) return;
      answers.set(alias, answer);
      timer ??= window.setTimeout(publish, 300);
    })).then(publish);
    return () => { request.abort(); window.clearTimeout(timer); };
  }, [key, version]);
  // A changed note or picture reads its own folder again, and its cards stay until the answer is there.
  useEffect(() => {
    const page = new AbortController();
    const stop = follow(noteNews, async changed => {
      for (const alias of JSON.parse(key) as string[]) {
        if (changed && !changed.includes(alias)) continue;
        const answer = await readBook(alias, page.signal);
        if (page.signal.aborted) return;
        setBooks(previous => new Map(previous).set(alias, keepPages(answer, previous.get(alias))));
      }
    });
    return () => { stop(); page.abort(); };
  }, [key]);
  async function retry(alias: string) {
    const signal = controller.current!.signal;
    setBooks(previous => new Map(previous).set(alias, { ...previous.get(alias), pending: true }));
    const answer = await readBook(alias, signal);
    if (!signal.aborted) setBooks(previous => new Map(previous).set(alias, keepPages(answer, previous.get(alias))));
  }
  const pages = aliases.flatMap(folder => (books.get(folder)?.pages ?? []).map(page => ({ folder, page })))
    .sort((a, b) => Date.parse(b.page.updated_at) - Date.parse(a.page.updated_at));
  const pictures = aliases.flatMap(folder => (books.get(folder)?.pictures ?? []).map(({ file, updated_at }) => ({ folder, file, updated_at })));
  return { books, pages, pictures, retry, loading: aliases.some(alias => !books.has(alias)) };
}

// The cache belongs to one signed-in directory. Always recheck the page list before reusing text.
export type PreviewCache = Map<string, string>;
export type ObservePreview = (element: Element, notify: (entry: IntersectionObserverEntry) => void) => () => void;

const observeOne: ObservePreview = (element, notify) => {
  const observer = new IntersectionObserver(entries => entries.forEach(notify));
  observer.observe(element);
  return () => observer.disconnect();
};

// Start the next row before the reader reaches it. The canvas still reads only visible cards.
export const observePage: ObservePreview = (element, notify) => {
  const observer = new IntersectionObserver(entries => entries.forEach(notify), { rootMargin: '0px 0px 320px' });
  observer.observe(element);
  return () => observer.disconnect();
};

export function usePreview(folder: string, page: PageInfo, cache: PreviewCache, limit = notebookLoadsAtOnce, observe = observeOne) {
  const target = useRef<HTMLDivElement>(null);
  const path = `/${encodeURIComponent(folder)}/pages/${encodeURIComponent(page.file)}`;
  const key = JSON.stringify([path, page.hash || page.updated_at]);
  const [preview, setPreview] = useState(() => ({ key, text: cache.get(key) }));
  const [failure, setFailure] = useState<PageInfo>();
  const [pending, setPending] = useState(false);
  const failed = failure === page;
  const text = cache.get(key) ?? preview.text;
  const loaded = cache.has(key) || (preview.key === key && text !== undefined);
  useEffect(() => {
    if (!failed || text === undefined) return;
    const resume = () => { if (!document.hidden) setPending(true); };
    window.addEventListener('focus', resume);
    document.addEventListener('visibilitychange', resume);
    return () => {
      window.removeEventListener('focus', resume);
      document.removeEventListener('visibilitychange', resume);
    };
  }, [failed, text]);
  useEffect(() => {
    if (!target.current || loaded || (failed && !pending)) return;
    let call: AbortController | undefined;
    const stop = observe(target.current, entry => {
      if (!entry.isIntersecting) {
        call?.abort();
        call = undefined;
        return;
      }
      if (call) return;
      call = new AbortController();
      const { signal } = call;
      previewLoad<PageRead>(path, signal, limit).then(value => {
        if (signal.aborted) return;
        const excerpt = value.content.slice(0, 1200);
        if (cache.size >= 60) cache.delete(cache.keys().next().value!);
        const actual = JSON.stringify([path, value.page.hash || value.page.updated_at]);
        cache.set(actual, excerpt);
        setPreview({ key, text: excerpt });
        setFailure(undefined);
        setPending(false);
      }).catch(() => {
        if (!signal.aborted) { setFailure(page); setPending(false); }
      });
    });
    return () => { stop(); call?.abort(); };
  }, [path, key, page, cache, loaded, failed, pending, limit, observe]);
  return { target, text, failed, pending, retry: () => setPending(true) };
}
