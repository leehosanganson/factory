import { Icon } from './icons';
import { AgentChip } from './thread-card';

export type RunDetails = {
  agent?: string;
  run?: { service_label: string; isolation: 'sandbox' | 'process'; model?: string; usage?: { model?: string; input?: number; cached?: number; output?: number } };
};

// runPlaces says where a run worked. Beside the status it is a mark with this name; Details has the words.
export const runPlaces = { sandbox: 'Sandboxed on your server', process: 'Ran without a sandbox' };

export function RunPlace({ run }: { run?: RunDetails['run'] }) {
  const words = run && runPlaces[run.isolation];
  if (!words) return null;
  const boxed = run.isolation === 'sandbox';
  return <span className="run-place" role="img" aria-label={words} title={words}><Icon name={boxed ? 'shield' : 'shieldOff'}/></span>;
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
