import { useEffect, useState } from 'react';
import { useTabReturn } from './project-directory';
import { onTicketNews } from './thread-events';
import { leftNoteSaved } from './live/leaving';
import { api, type ApiError } from './api';
import type { LinkedAsset } from './asset-links';

type LinkList = { assets: (LinkedAsset & { links?: string[] })[]; incomplete: boolean; legacy?: boolean };
const empty: LinkList = { assets: [], incomplete: false };

// Never keep a previous reader's list after a failed check or a change of target.
export function useAssetLinks(query: 'links' | 'linked_from', value?: string) {
  const path = !value ? '' : '/v1/assets?' + query + '=' + encodeURIComponent(value);
  const version = useTabReturn(path);
  const [answer, setAnswer] = useState<{ path: string; list: LinkList }>();
  useEffect(() => {
    if (!path) { setAnswer(undefined); return; }
    let tickets: Set<string | undefined> | undefined;
    let request: AbortController | undefined;
    async function read() {
      request?.abort();
      request = new AbortController();
      const { signal } = request;
      try {
        await leftNoteSaved();
        if (signal.aborted) return;
        const list = await api<LinkList>(path, { signal });
        if (signal.aborted) return;
        if (query === 'links' && Array.isArray(list.assets)) tickets = new Set(list.assets.filter(row => row.kind === 'ticket').map(row => row.id));
        setAnswer({ path, list: Array.isArray(list.assets) ? list : empty });
      } catch (err) {
        const status = (err as ApiError).status;
        if (!signal.aborted) setAnswer({ path, list: { assets: [], legacy: status === 400 || status === 404, incomplete: !status || status >= 500 } });
      }
    }
    void read();
    let timer: number | undefined;
    const unsubscribe = onTicketNews(ids => {
      if (tickets && ids && !ids.some(id => tickets?.has(id))) return;
      window.clearTimeout(timer);
      timer = window.setTimeout(read, 250);
    });
    return () => {
      request?.abort();
      window.clearTimeout(timer);
      unsubscribe();
    };
  }, [path, query, version]);
  return answer && answer.path === path ? answer.list : empty;
}
