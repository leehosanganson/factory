import { useState } from 'react';
import { IconButton, IconLink } from './icons';
import { Sheet } from './layer';
import type { TicketAsset } from './ticket-assets';
import './returned-files.css';

function size(bytes = 0) {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 ** 2) return Math.ceil(bytes / 1024) + ' KB';
  return (bytes / 1024 ** 2).toFixed(1) + ' MB';
}

export function ReturnedFiles({ rows, job }: { rows?: TicketAsset[]; job?: string }) {
  const [large, open] = useState<{ src: string; title: string }>();
  if (!job) return null;
  const files = rows?.filter(row => row.job_id === job && (row.kind === 'file' || row.kind === 'refusal'));
  if (!files?.length) return null;
  const still = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  return <div className="returned-files">
    {files.map(({ title = '', asset_id, media, size: bytes, refusal }) => {
      if (refusal) return <p key={title} data-message="error">{title}: {refusal}</p>;
      if (!asset_id) return null;
      const src = `/ui/api/v1/assets/${encodeURIComponent(asset_id)}/content/${encodeURIComponent(job)}`;
      const download = <IconLink label={`Download ${title}`} href={src} icon="download" download={title.split('/').pop()}/>;
      if (media?.startsWith('image/')) return <div key={asset_id} className="returned-picture">
        <button type="button" className="quiet" aria-label={`Open ${title}`} onClick={() => open({ src, title })}>
          {still && media !== 'image/jpeg' ? title : <img src={src} loading="lazy" alt={title}/>}
        </button>
      </div>;
      return <div key={asset_id} className="returned-item">
        {media?.startsWith('video/') && <video controls muted playsInline preload="metadata" src={src} aria-label={title}/>}
        <span>{title}</span><small className="muted">{size(bytes)}</small>{download}
      </div>;
    })}
    {large && <Sheet open className="returned-large" label={large.title} onClose={() => open(undefined)}>
      <div className="returned-item"><span>{large.title}</span>
        <IconLink icon="download" href={large.src} download={large.title.split('/').pop()} label={`Download ${large.title}`}/>
        <IconButton icon="close" label="Close" onClick={() => open(undefined)}/>
      </div>
      <img alt={large.title} src={large.src}/>
    </Sheet>}
  </div>;
}
