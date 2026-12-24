import { useEffect, useRef, useState } from 'react';
import { type PageInfo, type PageRead } from './notebook-api';
import { notebookLoad, notebookLoadsAtOnce } from './resource-loads';

// One queue across cards. Wait for a slot before starting the read's timeout.
const waiting = new Set<() => void>();
let running = 0;
export function previewLoad<T>(path: string, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const drop = () => {
      waiting.delete(start);
      reject(signal.reason);
    };
    const start = () => {
      waiting.delete(start);
      signal.removeEventListener('abort', drop);
      running++;
      notebookLoad<T>(path, signal).then(resolve, reject).finally(() => {
        running--;
        waiting.values().next().value?.();
      });
    };
    if (running < notebookLoadsAtOnce) start();
    else {
      waiting.add(start);
      signal.addEventListener('abort', drop, { once: true });
    }
  });
}

// The cache belongs to one signed-in directory. Always recheck the page list before reusing text.
export type PreviewCache = Map<string, string>;
export function usePreview(folder: string, page: PageInfo, cache: PreviewCache) {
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
    const observer = new IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting) {
          call?.abort();
          call = undefined;
          continue;
        }
        if (call) continue;
        call = new AbortController();
        const { signal } = call;
        previewLoad<PageRead>(path, signal).then(value => {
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
      }
    });
    observer.observe(target.current);
    return () => { observer.disconnect(); call?.abort(); };
  }, [path, key, page, cache, loaded, failed, pending]);
  return { target, text, failed, pending, retry: () => setPending(true) };
}
