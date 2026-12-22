import { AgentChip } from './thread-card';

export type RunDetails = {
  agent?: string;
  run?: { service_label: string; isolation: 'sandbox' | 'process' };
};

export function TrustLine({ job, checks, failed }: { job: RunDetails; checks?: string; failed?: boolean }) {
  const location = job.run?.isolation === 'sandbox' ? 'Sandboxed on your server' : job.run?.isolation === 'process' ? 'Ran on your server' : '';
  if (!job.agent && !job.run && !checks) return null;
  return (
    <p className="trust-line">
      {job.agent && <span className="agent-byline">Done by <AgentChip name={job.agent}/></span>}
      {job.run?.service_label && <span>{job.run.service_label}</span>}
      {location && <span>{location}</span>}
      {checks && <span className={failed ? 'checks-failed' : undefined}>{checks}</span>}
    </p>
  );
}
