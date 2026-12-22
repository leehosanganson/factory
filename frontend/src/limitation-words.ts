import { notebookChecksSkippedLimitation } from './notebook-api';
import { notebookReviewWords } from './notebook-review';
import { chosenNoChecksLimitation, noWebPagesLimitation } from './project-checks';
import { agentNotVerdictLimitation } from './request-review';

// Limitation sentences are fixed protocol values; show each in plain words.
// The Worker records this when its sandbox, not the agent, failed. It must match LimitationSandboxUnavailable in internal/jobs/manager.go.
const sandboxUnavailableLimitation = 'The sandbox or model gateway on the Worker failed, not the agent.';
export const limitationWords: Record<string, string> = {
  [agentNotVerdictLimitation]: 'The agent says it finished, but nobody has checked its work yet. Review the change before you use it.',
  'No operator-configured verification checks were run.': 'No automatic checks are set up for this project.',
  'Factory found no tests or checks to run in this project.': 'Factory found no tests or checks to run in this project.',
  [noWebPagesLimitation]: noWebPagesLimitation,
  [chosenNoChecksLimitation]: 'You can change this in Settings.',
  [notebookChecksSkippedLimitation]: notebookReviewWords,
  [sandboxUnavailableLimitation]: 'The agent did not cause this. The sandbox Factory runs agents in, or its link to the AI service, was not working. Try again in a few minutes. If it keeps happening, ask the person who runs Factory to check the sandbox.',
};
