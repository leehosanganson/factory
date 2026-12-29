import { createContext, useContext, useState } from 'react';
import { createPortal } from 'react-dom';
import { Icon, IconButton } from './icons';
import { Sheet } from './layer';
import { PageLinkContext } from './page-links';
import { linkedPicture } from './page-names';
import { UpdatedLine } from './updated';
import './styles/pictures.css';

// PictureFolder is where the pictures of the Markdown under it are read, below the notebook's address. A review sets it.
export const PictureFolder = createContext('pictures');

export function Picture({ address, alt, notebook, updated }: { address: string; alt: string; notebook?: string; updated?: string }) {
  const context = useContext(PageLinkContext);
  const name = notebook ?? context?.name;
  const folder = useContext(PictureFolder);
  const file = linkedPicture(address);
  if (!name || !file) return <>{alt || 'Picture'}</>;
  const src = `/ui/api/v1/folder/notebooks/${encodeURIComponent(name)}/${folder}/${encodeURIComponent(file)}`;
  return <PagePicture key={src} src={src} alt={alt} updated={updated} />;
}

function PagePicture({ src, alt, updated }: { src: string; alt: string; updated?: string }) {
  const [loaded, setLoaded] = useState<'waiting' | 'missing' | 'ready'>('waiting');
  const [open, setOpen] = useState(false);
  if (loaded === 'missing') return <span className="missing-picture" role="img" aria-label={`Missing picture: ${alt}`}><Icon name="warning" />{alt || 'Missing picture'}</span>;
  return <>
    <button type="button" className="page-picture" data-loading={loaded === 'waiting'} aria-label={alt || 'Picture'} aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <img src={src} loading="lazy" decoding="async" alt={alt} onLoad={() => setLoaded('ready')} onError={() => setLoaded('missing')} />
    </button>
    {open && createPortal(<Sheet open label={alt || 'Picture'} className="picture-view" onClose={() => setOpen(false)}>
      <IconButton icon="close" label="Close" onClick={() => setOpen(false)} />
      <img src={src} alt={alt} />
      <UpdatedLine time={updated}/>
    </Sheet>, document.body)}
  </>;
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
