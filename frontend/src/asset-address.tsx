import { useEffect, useState } from 'react';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { assetHref, assetID, type Asset } from './asset-links';
import { ListError, LoadingRows, Page } from './page';
import { decodeRequestID } from './route';

export const readAsset = (id: string, signal: AbortSignal) => api<Asset>('/v1/assets/' + encodeURIComponent(id), { signal });

const readFailure = 'This asset could not be opened.';

// AssetAddress is the page of an address such as #asset/A-142. It hands the asset's own address to open, which takes the
// place of this one. An asset the person may not see looks like one that never was.
export function AssetAddress({ hash, open }: { hash: string; open: (address: string) => void }) {
  const id = decodeRequestID(hash.slice('#asset/'.length));
  const [state, setState] = useState<'reading' | 'missing' | 'failed'>('reading');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!assetID(id)) { setState('missing'); return; }
    const controller = new AbortController();
    const { signal } = controller;
    setState('reading');
    readAsset(id, signal)
      .then(asset => { if (!signal.aborted) open(assetHref(asset)); })
      .catch(error => { if (!signal.aborted) setState((error as ApiError).status === 404 ? 'missing' : 'failed'); });
    return () => controller.abort();
  }, [id, attempt, open]);
  const missing = 'This asset is not available.';
  useAnnounce(state === 'missing' && missing);
  useAnnounce(state === 'failed' && readFailure, 'assertive');
  return <Page id="asset" title={assetID(id) || 'Asset'}>
    {state === 'reading' ? <LoadingRows/> : state === 'missing' ? <p className="muted" data-message="note">{missing}</p>
      : <ListError message={readFailure} retry={() => setAttempt(value => value + 1)}/>}
  </Page>;
}
