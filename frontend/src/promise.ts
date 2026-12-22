export const promiseSteps = [
  { title: 'Assign', text: 'Assign work to an agent.' },
  { title: 'Run', text: 'It runs on your own servers.' },
  { title: 'Approve', text: 'Nothing changes until you approve it.' },
] as const;

export const factoryPromise = promiseSteps.map(step => step.text).join(' ');
