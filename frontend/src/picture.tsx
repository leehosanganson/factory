import { createContext, useContext, useState } from 'react';
import { createPortal } from 'react-dom';
import { Icon, IconButton } from './icons';
import { Sheet } from './layer';
import { PageLinkContext, usePictureTime } from './page-links';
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
  return <PagePicture key={src} src={src} alt={alt} updated={updated} notebook={folder === 'pictures' ? name : undefined} file={file} />;
}

type PictureProps = { src: string; alt: string; updated?: string; notebook?: string; file: string };

export function PictureViewer({ src, alt, updated, notebook, file, close }: PictureProps & { close: () => void }) {
  const time = usePictureTime(notebook ?? '', file, !!notebook && !updated);
  return createPortal(<Sheet open label={alt || 'Picture'} className="picture-view" onClose={close}>
    <IconButton icon="close" label="Close" onClick={close} />
    <img src={src} alt={alt} />
    <UpdatedLine time={updated ?? time}/>
  </Sheet>, document.body);
}

function PagePicture(props: PictureProps) {
  const { src, alt } = props;
  const [loaded, setLoaded] = useState<'waiting' | 'missing' | 'ready'>('waiting');
  const [open, setOpen] = useState(false);
  if (loaded === 'missing') return <span className="missing-picture" role="img" aria-label={`Missing picture: ${alt}`}><Icon name="warning" />{alt || 'Missing picture'}</span>;
  return <>
    <button type="button" className="page-picture" data-loading={loaded === 'waiting'} aria-label={alt || 'Picture'} aria-haspopup="dialog" onClick={() => setOpen(true)}>
      <img src={src} loading="lazy" decoding="async" alt={alt} onLoad={() => setLoaded('ready')} onError={() => setLoaded('missing')} />
    </button>
    {open && <PictureViewer {...props} close={() => setOpen(false)} />}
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
