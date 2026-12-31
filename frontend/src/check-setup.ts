export type CheckSetup = {
  program: string;
  environment: 'host' | 'sandbox';
  installed?: string;
  minimum?: string;
  mixed?: boolean;
  worker_id?: string;
  worker_name?: string;
};

export function confirmedSetup(setup?: CheckSetup): setup is CheckSetup {
  return !!setup?.program && (setup.environment === 'host' || setup.environment === 'sandbox') &&
    ((setup.installed === undefined && setup.minimum === undefined) || !!(setup.installed && setup.minimum));
}

export function programLabel({ program, installed }: CheckSetup) {
  const label = program === 'go' ? 'Go' : program;
  return installed ? `${label} ${installed}` : label;
}

export const setupNeed = ({ minimum }: CheckSetup) => minimum ? `Needs ${minimum} or later` : 'Missing';

// The server sends a check's description (the command it ran) only to operators, so it is shown only when present.
// output is the end of what the check printed. The server sends it only to people who may read the changed lines.
export type CheckEvidence = { name: string; outcome: string; detail?: string; description?: string; output?: string; output_truncated?: boolean; duration_ms?: number; setup?: CheckSetup };

export function displayedCheck(check: CheckEvidence): CheckEvidence {
  if (!check.setup) return check;
  const stopped = check.outcome === 'failed' || (check.outcome === 'not_completed' && check.detail !== 'Check skipped.');
  if (!stopped || !confirmedSetup(check.setup)) return { ...check, setup: undefined };
  return { ...check, outcome: check.setup.mixed ? 'failed' : 'setup' };
}
