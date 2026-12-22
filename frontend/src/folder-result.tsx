import { useState } from 'react';
import { explain, runFolderResultAction } from './folder-settings';
import { runAction } from './actions';

export type FolderResult = { project: string; branch: string; applied: boolean; undone: boolean; can_approve?: boolean; applying?: boolean; approval_error?: string };

export function FolderResultLine({ jobID, result, operator, csrf, refresh }: { jobID: string; result: FolderResult; operator: boolean; csrf: string; refresh: () => void }) {
  const [busy, setBusy] = useState(false);

  const undo = async () => {
    setBusy(true);
    await runAction({
      label: (words: string) => words,
      run: async () => {
        let finished;
        try {
          finished = await runFolderResultAction(csrf, result.project, 'undo', jobID);
        } catch (cause) {
          throw new Error(explain(cause, 'Factory could not start that. Try again.'), { cause });
        } finally {
          refresh();
        }
        if (finished.status !== 'done') throw new Error(finished.message || 'Factory could not finish that. Check the project, then try again.');
        return finished.message || 'Undone.';
      },
      target: `folder:${jobID}`,
    });
    setBusy(false);
  };

  return <div className="folder-result">
    <p className="folder-result-line">{result.applied
      ? `The changes are now in ${result.project}.`
      : `Your changes are saved in ${result.project} as a separate saved copy named ${result.branch} (a branch).`}</p>
    {operator && result.applied && <p className="folder-result-actions">
      <button type="button" className="secondary" disabled={busy} onClick={() => void undo()}>Undo</button>
    </p>}
  </div>;
}
