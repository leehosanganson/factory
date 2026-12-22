import { AgentChip } from './thread-card';

export type RunDetails = {
  agent?: string;
  run?: { service_label: string; isolation: 'sandbox' | 'process'; model?: string };
};

// finished is false for any run that did not finish its work, such as one that failed, stopped or waits for an answer.
export function TrustLine({ job, checks, failed, finished = true }: { job: RunDetails; finished?: boolean; checks?: string; failed?: boolean }) {
  const location = job.run?.isolation === 'sandbox' ? 'Sandboxed on your server' : job.run?.isolation === 'process' ? 'Ran on your server' : '';
  if (!job.agent && !job.run && !checks) return null;
  return (
    <p className="trust-line">
      {job.agent && <span className="agent-byline">{finished ? 'Done by' : 'Run by'} <AgentChip name={job.agent}/></span>}
      {job.run?.service_label && <span>{job.run.service_label}</span>}
      {job.run?.model && <span>{job.run.model}</span>}
      {location && <span>{location}</span>}
      {checks && <span className={failed ? 'checks-failed' : undefined}>{checks}</span>}
    </p>
  );
}
