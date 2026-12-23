// A maker is a person who wrote in a version, or an agent with the person who approved its changes.
export type Maker = { name: string; agent?: string };

const list = (names: string[]) => names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0] ?? '';
const few = (names: string[]) => names.length > 3 ? `${names[0]}, ${names[1]} and ${names.length - 2} others` : list(names);
// The reader is "you" and an agent with no known name is "an agent", which start a sentence with a capital.
const starting = ([first, ...rest]: string[]) => [first === 'you' ? 'You' : first === 'an agent' ? 'An agent' : first, ...rest];

// makerWords says who made a version, one sentence for the people and one for each agent whose changes were approved.
// short is for a list: it counts a long row of people, and several agents. who is the server's own line, for a version with no names.
export function makerWords(who: string, makers: Maker[] = [], short = false): string[] {
  if (!makers.length) return [who === 'Before names were recorded' ? who : 'Made by ' + who];
  const names = short ? few : list;
  const people = makers.filter(({ agent }) => !agent).map(({ name }) => name);
  const approvers = new Map<string, Set<string>>();
  for (const { name, agent } of makers) if (agent) approvers.set(agent, (approvers.get(agent) ?? new Set()).add(name));
  // Agents whose changes the same people approved share a sentence.
  const groups = new Map<string, { by: string[]; agents: string[] }>();
  for (const [agent, set] of approvers) {
    const by = [...set], key = JSON.stringify(by);
    groups.set(key, { by, agents: [...groups.get(key)?.agents ?? [], agent === 'An agent' ? 'an agent' : agent] });
  }
  const changes = (agents: string[]) => list(agents.map((agent) => agent + "'s")) + ' changes';
  if (!people.length && groups.size === 1) {
    const [{ by, agents }] = groups.values();
    return [`${changes(starting(agents))}, approved by ${names(by)}`];
  }
  const approved = short && approvers.size > 1
    ? [`${names(starting([...new Set([...groups.values()].flatMap(({ by }) => by))]))} approved ${approvers.size} agents' changes`]
    : [...groups.values()].map(({ by, agents }) => `${names(starting(by))} approved ${changes(agents)}`);
  const sentences = [...(people.length ? ['Made by ' + names(people)] : []), ...approved];
  return sentences.length > 1 ? sentences.map((sentence) => sentence + '.') : sentences;
}
