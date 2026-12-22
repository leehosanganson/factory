import { useState } from 'react';
import { explain, runFolderResultAction } from './folder-settings';
import { runAction } from './actions';

export type FolderResult = { project: string; branch: string; applied: boolean; undone: boolean; can_approve?: boolean; applying?: boolean; approval_error?: string };

// Approve is offered only while can_approve is set. A change can be kept with none waiting for approval, as after a
// request is closed.
function folderResultWords({ project, applied, can_approve }: FolderResult) {
  if (applied) return `The changes are now in “${project}”.`;
  if (can_approve) return `The changes are kept apart from “${project}” until someone approves them.`;
  return `The changes are saved as a separate copy for “${project}”.`;
}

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
    <p className="folder-result-line">{folderResultWords(result)}</p>
    {operator && result.applied && <p className="folder-result-actions">
      <button type="button" className="secondary" disabled={busy} onClick={() => void undo()}>Undo</button>
    </p>}
  </div>;
}
