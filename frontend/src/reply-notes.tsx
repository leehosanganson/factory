import { createContext, useContext, useMemo, type ReactNode } from 'react';
import { useProjectAssets } from './asset-data';
import { notebookPageHref } from './notebook-links';

const Notes = createContext<ReadonlyMap<string, ReactNode> | null>(null);

// Only the authenticated project list supplies names and destinations. Never request a path from a reply.
export function ReplyNotes({ project, replies, children }: { project: string; replies: string[]; children: ReactNode }) {
  const list = useProjectAssets(project, replies.length > 0, JSON.stringify(replies));
  const notes = useMemo(() => {
    if (!list || list.incomplete) return null;
    const links = new Map<string, ReactNode>();
    for (const note of list.assets) {
      if (note.kind !== 'page' || !note.file || !note.title) continue;
      const path = 'pages/' + note.file;
      // Two notebooks in the same project can have a page with this name.
      links.set(path, links.has(path) ? null : <a href={notebookPageHref(note.project, note.file)}>{note.title}</a>);
    }
    return links;
  }, [list]);
  return <Notes value={notes}>{children}</Notes>;
}

const pathPattern = /(?<![^\s([{'"“‘])pages\/[^/\\\n]{1,120}\.md/gu;
const boundary = /^(?:$|[\s)\]}'"”’,;:!?]|\.(?:\s|$))/u;

export function ReplyText({ text, fallback }: { text: string; fallback?: ReactNode }) {
  const notes = useContext(Notes);
  if (fallback !== undefined) return notes?.get(text) ?? fallback;
  if (!notes?.size) return text;
  const words: ReactNode[] = [];
  let start = 0;
  for (const match of text.matchAll(pathPattern)) {
    // A filename can itself contain ".md ". Keep the longest complete match, even if ambiguous.
    let path = '';
    for (const end of match[0].matchAll(/\.md/g)) {
      const candidate = match[0].slice(0, end.index + 3);
      if (notes.has(candidate) && boundary.test(text.slice(match.index + candidate.length))) path = candidate;
    }
    const link = notes.get(path);
    if (!link) continue;
    words.push(text.slice(start, match.index), <span key={match.index}>{link}</span>);
    start = match.index + path.length;
  }
  return <>{words}{text.slice(start)}</>;
}
