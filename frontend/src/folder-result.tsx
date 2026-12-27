import { useState } from 'react';
import { Icon } from './icons';
import { explain, runFolderResultAction } from './folder-settings';
import { runAction } from './actions';

export type FolderResult = { project: string; branch: string; applied: boolean; undone: boolean; can_approve?: boolean; applying?: boolean; approval_error?: string; other_branch?: { open: string; expected: string } };

// otherBranchWords says why Approve asks first. It is the same sentence in the question and under the button.
export const otherBranchWords = ({ open, expected }: { open: string; expected: string }) => expected ? `Branch ${open} is open, but this change started from ${expected}.` : `Branch ${open} is open.`;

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

  // The picture is where the change is: on its way to the folder, in it, or kept apart from it.
  return <div className="folder-result" data-state={result.applied ? 'applied' : result.can_approve ? 'waiting' : 'apart'}>
    <span className="result-place" role="img" aria-label={folderResultWords(result)} title={folderResultWords(result)}>
      {result.applied ? <Icon name="check"/> : result.can_approve && <Icon name="arrow"/>}
      <Icon name="folder"/><span className="result-place-name">{result.project}</span>
    </span>
    {!result.applied && !result.can_approve && <span className="muted">Separate copy</span>}
    {operator && result.applied && <button type="button" className="secondary" disabled={busy} onClick={() => void undo()}>Undo</button>}
  </div>;
}
