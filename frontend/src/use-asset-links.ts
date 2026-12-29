import { useEffect, useState } from 'react';
import { api, type ApiError } from './api';
import type { LinkedAsset } from './asset-links';

type LinkList = { assets: (LinkedAsset & { links?: string[] })[]; incomplete: boolean; legacy?: boolean };
const empty: LinkList = { assets: [], incomplete: false };

// Never keep a previous reader's list after a failed check or a change of target.
export function useAssetLinks(query: 'links' | 'linked_from', value?: string) {
  const path = !value ? '' : '/v1/assets?' + query + '=' + encodeURIComponent(value);
  const [answer, setAnswer] = useState<{ path: string; list: LinkList }>();
  useEffect(() => {
    if (!path) return;
    let request: AbortController | undefined;
    async function read() {
      request?.abort();
      request = new AbortController();
      const { signal } = request;
      try {
        const list = await api<LinkList>(path, { signal });
        if (!signal.aborted) setAnswer({ path, list: Array.isArray(list.assets) ? list : empty });
      } catch (err) {
        const status = (err as ApiError).status;
        if (!signal.aborted) setAnswer({ path, list: { assets: [], legacy: status === 400 || status === 404, incomplete: !status || status >= 500 } });
      }
    }
    void read();
    const timer = window.setInterval(() => { if (!document.hidden) void read(); }, 30000);
    window.addEventListener('focus', read);
    return () => {
      request?.abort();
      window.clearInterval(timer);
      window.removeEventListener('focus', read);
    };
  }, [path]);
  return answer && answer.path === path ? answer.list : empty;
}
