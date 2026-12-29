import { useContext, useEffect, useState } from 'react';
import { api } from './api';
import { assetID, assetPattern, type AssetMap, type LinkedAsset } from './asset-links';
import { FolderNames } from './folder-names';

type Listing = { assets: LinkedAsset[]; incomplete: boolean };
const read = (query: string, signal: AbortSignal) => api<Listing>('/v1/assets?' + query, { signal });

const empty: LinkedAsset[] = [];

export function useProjectAssets(project: string, open: boolean, revision = '') {
  const [list, setList] = useState<Listing & { project: string; revision: string }>();
  const current = list?.project === project && list.revision === revision ? list : undefined;
  useEffect(() => {
    if (!project || !open || current) return;
    const controller = new AbortController();
    read('project=' + encodeURIComponent(project), controller.signal).then(data => {
      if (!controller.signal.aborted) setList({ ...data, project, revision });
    }).catch(() => {
      if (!controller.signal.aborted) setList(undefined);
    });
    return () => controller.abort();
  }, [project, open, revision, current]);
  return current;
}

export function useAssetChoices(project: string, query?: string) {
  const current = useProjectAssets(project, query !== undefined);
  const [extra, setExtra] = useState<LinkedAsset>();
  const folders = useContext(FolderNames)(project).project?.folders;
  const rows = current?.assets ?? empty;
  const id = assetID(/^\d+$/.test(query ?? '') ? 'A-' + query : query ?? '');
  const missing = current?.incomplete && !rows.some(row => row.asset_id === id) ? id : '';
  useEffect(() => {
    if (!missing) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      read('ids=' + missing, controller.signal).then(data => {
        if (!controller.signal.aborted) setExtra(data.assets[0]);
      }).catch(() => {});
    }, 180);
    return () => { clearTimeout(timer); controller.abort(); };
  }, [missing]);
  // Unlike the project listing, an ID lookup can return work from another project.
  return extra && extra.asset_id === missing && (extra.project === project || folders?.includes(extra.project)) ? [extra, ...rows] : rows;
}

export function useLinkedAssets(text: string) {
  const [assets, setAssets] = useState<AssetMap>(new Map());
  const ids = [...new Set(Array.from(text.matchAll(assetPattern), match => match[2]))].join(',');
  useEffect(() => {
    if (!ids) return;
    const controller = new AbortController();
    const all = ids.split(',');
    const batches = [];
    for (let i = 0; i < all.length; i += 100) {
      batches.push(read('ids=' + all.slice(i, i + 100).join(','), controller.signal).then(data => data.assets, () => []));
    }
    void Promise.all(batches).then(rows => {
      if (!controller.signal.aborted) setAssets(new Map(rows.flat().map(row => [row.asset_id, row])));
    });
    return () => controller.abort();
  }, [ids]);
  return assets;
}
