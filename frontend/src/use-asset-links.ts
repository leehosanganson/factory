import { useEffect, useRef, useState } from 'react';
import { useTabReturn } from './project-directory';
import { readOnNews, readSignal } from './read-on-news';
import { leftNoteSaved } from './live/leaving';
import { api, type ApiError } from './api';
import type { LinkedAsset } from './asset-links';

type LinkList = { assets: (LinkedAsset & { links?: string[] })[]; incomplete: boolean; legacy?: boolean };
const empty: LinkList = { assets: [], incomplete: false };

// Never keep a previous reader's list after a failed check or a change of target. With tickets, news about others is
// left out, and a ticket that comes or goes is news too.
export function useAssetLinks(query: 'links' | 'linked_from', value?: string, tickets?: string[]) {
  const path = !value ? '' : '/v1/assets?' + query + '=' + encodeURIComponent(value);
  const version = useTabReturn(path);
  const [answer, setAnswer] = useState<{ path: string; list: LinkList }>();
  const members = tickets && [...tickets].sort().join(' ');
  const known = useRef(members);
  const refresh = useRef<() => void>(undefined);
  useEffect(() => {
    if (!path) { setAnswer(undefined); return; }
    const { soon, stop } = readOnNews(async page => {
      const signal = readSignal(page);
      try {
        await leftNoteSaved();
        if (page.aborted) return;
        const list = await api<LinkList>(path, { signal });
        if (!page.aborted) setAnswer({ path, list: Array.isArray(list.assets) ? list : empty });
      } catch (err) {
        const status = (err as ApiError).status;
        if (!page.aborted) setAnswer({ path, list: { assets: [], legacy: status === 400 || status === 404, incomplete: !status || status >= 500 } });
      }
    }, ids => !ids || known.current === undefined || ids.some(id => known.current!.split(' ').includes(id)));
    refresh.current = soon;
    return () => { refresh.current = undefined; stop(); };
  }, [path, query, version]);
  useEffect(() => {
    if (known.current === members) return;
    known.current = members;
    refresh.current?.();
  }, [members]);
  return answer && answer.path === path ? answer.list : empty;
}
