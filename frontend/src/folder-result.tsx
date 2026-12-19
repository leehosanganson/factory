import { useState } from 'react';
import { Icon } from './icons';
import { explain, runFolderResultAction } from './folder-settings';
import { useAnnounce } from './announcer';

export type FolderResult = { project: string; branch: string; applied: boolean; undone: boolean };

// FolderResultLine says where a folder job's change is kept. Operators also get
// Apply and Undo; teammates see the line only. For unfinished work (failed or
// stopped) Apply is not offered, but Undo stays so an applied result can be taken back.
export function FolderResultLine({ jobID, result, operator, csrf, refresh, unfinished = false }: { jobID: string; result: FolderResult; operator: boolean; csrf: string; refresh: () => void; unfinished?: boolean }) {
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');

  const act = async (kind: 'apply' | 'undo') => {
    setBusy(true); setNote(''); setError('');
    try {
      const finished = await runFolderResultAction(csrf, result.project, kind, jobID);
      if (finished.status === 'done') setNote(finished.message || (kind === 'apply' ? 'Applied to your project.' : 'Undone.'));
      else setError(finished.message || 'Factory could not finish that. Check the project, then try again.');
    } catch (cause) {
      setError(explain(cause, 'Factory could not start that. Try again.'));
    } finally {
      setBusy(false);
      refresh();
    }
  };

  useAnnounce(note);
  useAnnounce(error, 'assertive');
  return <div className="folder-result">
    <p className="folder-result-line">Your changes are saved in {result.project} as a separate saved copy named {result.branch} (a branch).</p>
    {operator && <p className="folder-result-actions">
      {!unfinished && <button type="button" disabled={busy || result.applied} onClick={() => void act('apply')}><Icon name="check" />Apply to project</button>}
      <button type="button" className="secondary" disabled={busy || result.undone} onClick={() => void act('undo')}>Undo</button>
    </p>}
    {note && <p className="muted" data-message="note">{note}</p>}
    {error && <p className="error" data-message="error">{error}</p>}
  </div>;
}
