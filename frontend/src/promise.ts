export const promiseSteps = [
  { title: 'Assign', icon: 'assign', text: 'Assign work to an agent.' },
  { title: 'Run', icon: 'workbench', text: 'It runs on your own servers.' },
  { title: 'Approve', icon: 'checkCircle', text: 'Nothing changes until you approve it.' },
] as const;

export const factoryPromise = promiseSteps.map(step => step.text).join(' ');
