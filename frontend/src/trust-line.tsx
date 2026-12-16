import { Icon } from './icons';
import { AgentChip } from './thread-card';

export type RunDetails = {
  agent?: string;
  run?: { service_label: string; isolation: 'sandbox' | 'process' };
};

export function TrustLine({ job, checks, failed, passed }: { job: RunDetails; checks?: string; failed?: boolean; passed?: boolean }) {
  const location = job.run?.isolation === 'sandbox' ? 'Sandboxed on your server' : job.run?.isolation === 'process' ? 'Ran on your server' : '';
  if (!job.agent && !job.run && !checks) return null;
  return (
    <p className="trust-line">
      {job.agent && <span className="agent-byline">Done by <AgentChip name={job.agent}/></span>}
      {job.run?.service_label && <span><Icon name="service" />{job.run.service_label}</span>}
      {location && <span><Icon name="server" />{location}</span>}
      {checks && <span className={failed ? 'checks-failed' : undefined}><Icon name={failed ? 'close' : passed ? 'check' : 'operations'} />{checks}</span>}
    </p>
  );
}
