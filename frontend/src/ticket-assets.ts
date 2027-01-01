export type TicketAsset = {
  group?: 'changed' | 'mentioned';
  kind: string; at: string; removable: boolean; by?: { id: string; name: string; kind: string };
  asset_id?: string; title?: string; project?: string; id?: string; file?: string; type?: string; done?: boolean;
  number?: number; url?: string; state?: string; job_id?: string; files?: number; size?: number; media?: string; refusal?: string;
};

function line(row: TicketAsset) {
  const { kind, asset_id, number, url, job_id, files } = row;
  switch (kind) {
    case 'pull_request': {
      if (!url || !URL.canParse(url) || new URL(url).protocol !== 'https:') return;
      const gitlab = new URL(url).pathname.includes('/-/merge_requests/');
      const ref = `${gitlab ? '!' : '#'}${number}`;
      const title = row.title ? `${ref} ${row.title}` : `${gitlab ? 'Merge' : 'Pull'} request ${ref}`;
      const state = row.state === 'waiting' ? 'open' : row.state?.replaceAll('_', ' ');
      return { key: url, title, href: url, icon: 'pullRequest' as const, host: gitlab ? 'GitLab' : 'GitHub', state, row };
    }
    case 'download':
      if (!job_id) return;
      return { key: `job:${job_id}`, title: `Download ${files} ${files === 1 ? 'file' : 'files'}`, icon: 'download' as const,
        href: `/ui/api/v1/jobs/${encodeURIComponent(job_id)}/download`, row };
    case 'file': case 'ticket': case 'page': case 'picture': case 'schedule': case 'code': {
      if (!asset_id) return;
      const title = row.title || row.file || asset_id;
      return { key: asset_id, title, asset: { ...row, kind, asset_id, title, project: row.project ?? '' }, row };
    }
  }
}

// The server orders ties too. Preserve that order and count only lines we can open.
export function assetLines(rows: TicketAsset[] = [], expanded = false, group: 'changed' | 'mentioned' = 'changed') {
  const seen = new Set<string>();
  const all = rows.filter(row => {
    if (row.kind !== 'file' || !row.asset_id) return true;
    if (seen.has(row.asset_id)) return false;
    seen.add(row.asset_id);
    return true;
  }).filter(row => (row.group ?? (row.by?.kind === 'person' ? 'mentioned' : 'changed')) === group)
    .map(line).filter(item => item !== undefined);
  return { total: all.length, lines: expanded ? all : all.slice(0, 5), more: Math.max(0, all.length - 5) };
}

export function changeAsset(rows: TicketAsset[] = [], id: string, added?: TicketAsset) {
  const rest = rows.filter(row => row.asset_id !== id);
  return added ? [added, ...rest] : rest;
}
