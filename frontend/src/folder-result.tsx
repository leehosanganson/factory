import { useState } from 'react';
import { Icon } from './icons';
import { explain, runFolderResultAction } from './folder-settings';
import { runAction } from './actions';

export type FolderResult = { project: string; branch: string; applied: boolean; undone: boolean };

// FolderResultLine says where a folder job's change is kept. Operators also get
// Apply and Undo; teammates see the line only. For unfinished work (failed or
// stopped) Apply is not offered, but Undo stays so an applied result can be taken back.
// Apply's toast offers Undo for 10 seconds; the Undo button stays for later.
export function FolderResultLine({ jobID, result, operator, csrf, refresh, unfinished = false }: { jobID: string; result: FolderResult; operator: boolean; csrf: string; refresh: () => void; unfinished?: boolean }) {
  const [busy, setBusy] = useState(false);

  // folderAction runs Apply or Undo to the end and returns the server's words for it, or throws the reason it failed.
  const folderAction = async (kind: 'apply' | 'undo') => {
    let finished;
    try {
      finished = await runFolderResultAction(csrf, result.project, kind, jobID);
    } catch (cause) {
      throw new Error(explain(cause, 'Factory could not start that. Try again.'), { cause });
    } finally {
      refresh();
    }
    if (finished.status !== 'done') throw new Error(finished.message || 'Factory could not finish that. Check the project, then try again.');
    return finished.message || (kind === 'apply' ? 'Applied to your project.' : 'Undone.');
  };

  const act = async (kind: 'apply' | 'undo') => {
    setBusy(true);
    await runAction({
      label: (words: string) => words,
      run: () => folderAction(kind),
      undo: kind === 'apply' ? () => folderAction('undo') : undefined,
      // The target ties Apply and the visible Undo together, so pressing one ends the other's Undo (the line keeps
      // its own Undo button, so it shows no chip).
      target: `folder:${jobID}`,
    });
    setBusy(false);
  };

  return <div className="folder-result">
    <p className="folder-result-line">Your changes are saved in {result.project} as a separate saved copy named {result.branch} (a branch).</p>
    {operator && <p className="folder-result-actions">
      {!unfinished && <button type="button" disabled={busy || result.applied} onClick={() => void act('apply')}><Icon name="check" />Apply to project</button>}
      <button type="button" className="secondary" disabled={busy || result.undone} onClick={() => void act('undo')}>Undo</button>
    </p>}
  </div>;
}
