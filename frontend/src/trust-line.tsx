import { Icon } from './icons';
import { AgentChip } from './thread-card';

export type RunDetails = {
  agent?: string;
  run?: { service_label: string; isolation: 'sandbox' | 'process'; model?: string };
};

// RunPlace says where a run worked. A sandbox is the expected answer and is a mark; a run without one is always said in words.
export function RunPlace({ run }: { run?: RunDetails['run'] }) {
  if (run?.isolation === 'sandbox')
    return <span className="run-place" role="img" aria-label="Sandboxed on your server" title="Sandboxed on your server"><Icon name="shield"/></span>;
  if (run?.isolation === 'process') return <span className="run-place unboxed">Ran without a sandbox</span>;
  return null;
}

// TrustLine shows who did a run and where: the agent's face, the service that got the text, then the mark for the place.
export function TrustLine({ job, avatarOnly }: { job: RunDetails; avatarOnly?: boolean }) {
  if (!job.agent && !job.run) return null;
  return <span className="trust-line">
    {job.agent && <AgentChip name={job.agent} avatarOnly={avatarOnly}/>}
    {job.run?.service_label && <span className="muted">{job.run.service_label}</span>}
    <RunPlace run={job.run}/>
  </span>;
}
