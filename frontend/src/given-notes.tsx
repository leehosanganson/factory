import { Icon } from './icons';
import { useFolderLabel } from './folder-names';
import { notebookPageHref } from './notebook-links';
import { typeOf } from './page-types';
import { plural } from './request-review';

export type GivenNote = { folder: string; file: string; title: string; kind?: string };

// GivenNotes lists the notes an agent got copies of for a run. Factory knows what it handed over, not what the agent opened.
export function GivenNotes({ notes, total = 0 }: { notes?: GivenNote[]; total?: number }) {
  const folderLabel = useFolderLabel();
  if (!notes?.length) return null;
  const several = notes.some((note) => note.folder !== notes[0].folder);
  const more = total - notes.length;
  return (
    <details className="given-notes">
      <summary>Given {plural(Math.max(total, notes.length), 'note')}</summary>
      <ul className={several ? 'with-notebooks' : undefined}>
        {notes.map((note) => (
          <li key={note.folder + '/' + note.file}>
            <a href={notebookPageHref(note.folder, note.file)}>
              <Icon name={typeOf(note.kind).icon}/><span>{note.title}<span className="visually-hidden">, {typeOf(note.kind).name}</span></span>
              {several && <span className="given-notes-from">{folderLabel(note.folder).folder}</span>}
            </a>
          </li>
        ))}
        {more > 0 && <li className="muted">{more} more</li>}
      </ul>
    </details>
  );
}
