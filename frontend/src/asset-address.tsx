import { useEffect, useState } from 'react';
import { useAnnounce } from './announcer';
import { api, type ApiError } from './api';
import { pageHref } from './notebook-links';
import { ListError, LoadingRows, Page } from './page';
import { folderAddress } from './project-directory';
import { decodeRequestID, scheduleHref } from './route';

export type Asset = { asset_id: string; kind: 'ticket' | 'page' | 'picture' | 'schedule' | 'code'; title?: string; project?: string; id?: string; file?: string };

const written = /^a-[1-9]\d*$/i;
// assetID reads typed text as an asset's ID, in the way the server writes it, or as ''.
export const assetID = (text: string) => written.test(text) ? text.toUpperCase() : '';
export const readAsset = (id: string, signal: AbortSignal) => api<Asset>('/v1/assets/' + encodeURIComponent(id), { signal });
export const pictureHref = (notebook: string, file: string) => `/ui/api/v1/folder/notebooks/${encodeURIComponent(notebook)}/pictures/${encodeURIComponent(file)}`;

export function assetHref({ kind, id = '', project = '', file = '' }: Asset) {
  switch (kind) {
    case 'ticket': return '#request/' + encodeURIComponent(id);
    case 'schedule': return scheduleHref(id);
    case 'page': return pageHref(project, file);
    case 'picture': return pictureHref(project, file);
    case 'code': return folderAddress + encodeURIComponent(project);
  }
}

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
