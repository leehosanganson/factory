import { useMemo, type ReactNode } from 'react';
import { useProjectAssets } from './asset-data';
import { notebookPageHref } from './notebook-links';
import { NoteLinks } from './reply-text';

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
  return <NoteLinks value={notes}>{children}</NoteLinks>;
}
