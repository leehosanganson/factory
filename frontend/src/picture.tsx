import { createContext, useContext, useState } from 'react';
import { createPortal } from 'react-dom';
import { Icon, IconButton } from './icons';
import { Sheet } from './layer';
import { PageLinkContext } from './page-links';
import { AssetLinks } from './asset-links';
import { linkedPicture } from './page-names';
import './styles/pictures.css';

// PictureFolder is where the pictures of the Markdown under it are read, below the notebook's address. A review sets it.
export const PictureFolder = createContext('pictures');

export const ProjectPictures = createContext<ReadonlyMap<string, string | null> | null>(null);

export function Picture({ address, alt, notebook }: { address: string; alt: string; notebook?: string }) {
  const context = useContext(PageLinkContext);
  const folder = useContext(PictureFolder);
  const pictures = useContext(ProjectPictures);
  const file = linkedPicture(pictures ? address.replace(/^(?:pages|pictures)\//, '') : address);
  const name = notebook ?? context?.name ?? (file && pictures?.get(file));
  if (/^https?:\/\//i.test(address)) {
    const github = /^https:\/\/(?:github\.com\/user-attachments\/assets|(?:user-images|private-user-images|raw)\.githubusercontent\.com)\//i;
    if (!pictures || !github.test(address)) return <a href={address} target="_blank" rel="noopener noreferrer">{alt || address}</a>;
    const src = '/ui/api/picture?url=' + encodeURIComponent(address);
    return <PagePicture key={src} src={src} alt={alt || 'Picture'} original={address} />;
  }
  if (!name || !file) return <>{alt || 'Picture'}</>;
  const src = `/ui/api/v1/folder/notebooks/${encodeURIComponent(name)}/${folder}/${encodeURIComponent(file)}`;
  return <PagePicture key={src} src={src} alt={alt} />;
}

function PagePicture({ src, alt, original }: { src: string; alt: string; original?: string }) {
  const [loaded, setLoaded] = useState<'waiting' | 'missing' | 'ready'>('waiting');
  const [open, setOpen] = useState(false);
  if (loaded === 'missing') return <a className="missing-picture" href={original ?? src} target="_blank" rel="noopener noreferrer"><span role="img" aria-label={`Missing picture: ${alt}`}><Icon name="warning" />{alt || 'Missing picture'}</span></a>;
  return <>
    <button type="button" className="page-picture" data-loading={loaded === 'waiting'} aria-label={alt || 'Picture'} aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <img src={src} loading="lazy" decoding="async" alt={alt} onLoad={() => setLoaded('ready')} onError={() => setLoaded('missing')} />
    </button>
    {open && createPortal(<Sheet open label={alt || 'Picture'} className="picture-view" onClose={() => setOpen(false)}>
      <IconButton icon="close" label="Close" onClick={() => setOpen(false)} />
      <img src={src} alt={alt} />
    </Sheet>, document.body)}
  </>;
}

export function AssetPicture({ id, label, fallback }: { id: string; label: string; fallback: React.ReactNode }) {
  const asset = useContext(AssetLinks).get(id);
  const ticket = useContext(ProjectPictures);
  if (!ticket || asset?.kind !== 'picture' || !asset.file) return fallback;
  return <Picture notebook={asset.project} address={encodeURIComponent(asset.file)} alt={label || asset.title} />;
}

export function FailedPicture({ src, title, reason, onRetry, onRemove }: { src: string; title: string; reason: string; onRetry?: () => void; onRemove: () => void }) {
  return <span className="failed-picture" role="group" aria-label={title}>
    {src && <img src={src} alt="" />}
    <span className="failed-reason"><Icon name="warning" /><span>{reason}</span>
      {onRetry && <IconButton icon="refresh" label="Try again" onClick={onRetry} />}
      <IconButton icon="close" label="Remove" onClick={onRemove} />
    </span>
  </span>;
}
