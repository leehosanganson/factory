import { notebookChecksSkippedLimitation } from './notebook-api';
import { chosenNoChecksLimitation, noWebPagesLimitation } from './project-checks';
import { agentNotVerdictLimitation } from './run-checks';

// Limitation sentences are fixed protocol values; show each in plain words.
// The Worker records this when its sandbox, not the agent, failed. It must match LimitationSandboxUnavailable in internal/jobs/manager.go.
const sandboxUnavailableLimitation = 'The sandbox or model gateway on the Worker failed, not the agent.';
// The Worker records this when a person stopped a run in the sandbox and its changes could not be kept. It must match LimitationStoppedWorkNotKept in internal/jobs/manager.go.
const stoppedWorkNotKeptLimitation = 'The run was stopped, and its changes could not be kept.';
// The Worker records this when a steer note paused a sandboxed run and its work could not be kept, so the agent started again. It must match LimitationNotePausedWorkNotKept in internal/jobs/manager.go.
const notePausedWorkNotKeptLimitation = 'A note paused the agent, but Factory could not keep its work so far. It started again with your note.';
export const limitationWords: Record<string, string> = {
  [agentNotVerdictLimitation]: 'The agent can still be wrong, so read the change before you use it.',
  'No operator-configured verification checks were run.': 'No automatic checks are set up for this project.',
  'Factory found no tests or checks to run in this project.': 'Factory found no tests or checks to run in this project.',
  [noWebPagesLimitation]: noWebPagesLimitation,
  [chosenNoChecksLimitation]: 'You can change this in Settings.',
  [notebookChecksSkippedLimitation]: 'Review the changes before you keep them. Factory does not run checks on notes.',
  [sandboxUnavailableLimitation]: 'The agent did not cause this. The sandbox Factory runs agents in, or its link to the AI service, was not working. Try again in a few minutes. If it keeps happening, ask the person who runs Factory to check the sandbox.',
  'Factory could not keep the unfinished work.': 'Factory could not keep the unfinished work.',
  'Factory could not save the download.': 'Factory could not save the download.',
  [stoppedWorkNotKeptLimitation]: 'The changes from this run could not be kept when it was stopped. New instructions start from the work as it was before this run.',
  [notePausedWorkNotKeptLimitation]: 'Your note paused the agent, and its work so far could not be kept, so it started again with your note. Check the result carefully.',
};
