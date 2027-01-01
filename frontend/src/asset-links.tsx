import { createContext, useContext } from 'react';
import { pageHref } from './notebook-links';
import { folderAddress, scheduleHref } from './route';
import { Icon, Tooltip } from './icons';
import { typeOf } from './page-types';
import './asset-links.css';

export type Asset = { asset_id: string; kind: 'ticket' | 'page' | 'picture' | 'file' | 'schedule' | 'code'; title?: string; project?: string; id?: string; file?: string };

export const assetLooks = {
  ticket: { word: 'Ticket', icon: 'checkCircle' }, page: { word: 'Note', icon: 'page' }, picture: { word: 'File', icon: 'picture' },
  file: { word: 'File', icon: 'download' }, schedule: { word: 'Schedule', icon: 'clock' }, code: { word: 'Code', icon: 'code' },
} as const;

const written = /^a-[1-9]\d*$/i;
// assetID reads typed text as an asset's ID, in the way the server writes it, or as ''.
export const assetID = (text: string) => written.test(text) ? text.toUpperCase() : '';

export const pictureHref = (notebook: string, file: string) => `#everything?notebook=${encodeURIComponent(notebook)}&picture=${encodeURIComponent(file)}`;

export function assetHref({ kind, asset_id, id = '', project = '', file = '' }: Asset, version = 'current') {
  switch (kind) {
    case 'ticket': return '#request/' + encodeURIComponent(id);
    case 'schedule': return scheduleHref(id);
    case 'page': return pageHref(project, file);
    case 'file': return `/ui/api/v1/assets/${encodeURIComponent(asset_id)}/content/${encodeURIComponent(version)}`;
    case 'picture': return pictureHref(project, file);
    case 'code': return folderAddress + encodeURIComponent(project);
  }
}

export type LinkedAsset = Asset & { title: string; project: string; type?: string; done?: boolean };

export const assetLink = ({ title, asset_id }: Pick<LinkedAsset, 'title' | 'asset_id'>) =>
  '[' + title.replace(/[[\]\\]/g, '\\$&') + '](#asset/' + asset_id + ')';
export const assetWords = (label: string) => label.replace(/\\([[\]\\])/g, '$1');
export const assetAddress = /^#asset\/(A-[1-9]\d*)$/;
export const assetPattern = /\[((?:[^[\]\\\n]|\\[[\]\\]){0,4000})\]\(#asset\/(A-[1-9]\d*)\)/g;

export function matchingAssets(rows: LinkedAsset[], query: string) {
  const word = query.toLowerCase();
  const matches = rows.filter(row => row.title.toLowerCase().includes(word) || row.asset_id.toLowerCase().includes(word));
  const exact = matches.find(row => row.asset_id === word.toUpperCase() || row.asset_id === 'A-' + word);
  return exact ? [exact, ...matches.filter(row => row !== exact)] : matches.slice(0, word ? undefined : 5);
}

export type AssetMap = ReadonlyMap<string, LinkedAsset>;
export const AssetLinks = createContext<AssetMap>(new Map());

function look(asset: LinkedAsset) {
  if (asset.kind === 'page') return typeOf(asset.type);
  const { word, icon } = assetLooks[asset.kind];
  return { name: word, icon: asset.kind === 'ticket' && !asset.done ? 'todo' as const : icon };
}

export function AssetTitle({ asset }: { asset: LinkedAsset }) {
  const { name, icon } = look(asset);
  return <span className="asset-title"><span role="img" aria-label={name} data-done={asset.done || undefined}><Icon name={icon}/></span><span>{asset.title}</span></span>;
}

export function AssetChip({ asset, label }: { asset?: LinkedAsset; label: string }) {
  if (!asset) return <span className="asset-words muted">{assetWords(label)}</span>;
  const state = asset.kind === 'ticket' ? asset.done ? 'Done' : 'Open' : '';
  const meta = [look(asset).name, asset.asset_id, state].filter(Boolean).join(' · ');
  return <a className="asset-chip" href={assetHref(asset)} aria-label={asset.title + ', ' + meta}>
    <AssetTitle asset={asset}/><Tooltip label={meta} detail={asset.title}/>
  </a>;
}

export function AssetAnchor({ id, label }: { id: string; label: string }) {
  return <AssetChip asset={useContext(AssetLinks).get(id)} label={label}/>;
}
