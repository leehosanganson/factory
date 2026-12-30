// A maker is a person who wrote in a version, or an agent with the person who approved its changes. A direct maker is an
// agent a person connected, which wrote for them; its name says both, such as "Claude, for Dana Lee".
export type Maker = { name: string; agent?: string; direct?: boolean };

// What the server says when a version has no names, and when it no longer knows a person's or an agent's name.
export const noNames = 'Before names were recorded';
export const unknownPerson = 'Someone';
export const unknownAgent = 'An agent';

const list = (names: string[]) => names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : names[0] ?? '';
// The reader is "you" and an agent with no known name is "an agent", which start a sentence with a capital.
const starting = ([first, ...rest]: string[]) => [first === 'you' ? 'You' : first === 'an agent' ? unknownAgent : first, ...rest];

// makerGroups sorts a version's makers into the people who wrote in it, and the agents with who approved their changes.
// Agents whose changes the same people approved share a group.
export function makerGroups(makers: Maker[]) {
  const people = makers.filter(({ agent }) => !agent).map(({ name }) => name);
  const approvers = new Map<string, Set<string>>();
  for (const { name, agent } of makers) if (agent) approvers.set(agent, (approvers.get(agent) ?? new Set()).add(name));
  const groups = new Map<string, { by: string[]; agents: string[] }>();
  for (const [agent, set] of approvers) {
    const by = [...set], key = JSON.stringify(by);
    groups.set(key, { by, agents: [...groups.get(key)?.agents ?? [], agent] });
  }
  return { people, groups: [...groups.values()] };
}

// makerWords says who made a version in full, one sentence for the people and one for each group of agents whose changes
// were approved. who is the server's own line, for a version with no names.
export function makerWords(who: string, makers: Maker[] = []): string[] {
  if (!makers.length) return [who === noNames ? who : 'Made by ' + who];
  const { people, groups } = makerGroups(makers);
  const inside = (agents: string[]) => agents.map((agent) => agent === unknownAgent ? 'an agent' : agent);
  const changes = (agents: string[]) => list(agents.map((agent) => agent + "'s")) + ' changes';
  if (!people.length && groups.length === 1) {
    const [{ by, agents }] = groups;
    return [`${changes(starting(inside(agents)))}, approved by ${list(by)}`];
  }
  const sentences = [
    ...(people.length ? ['Made by ' + list(people)] : []),
    ...groups.map(({ by, agents }) => `${list(starting(by))} approved ${changes(inside(agents))}`),
  ];
  return sentences.length > 1 ? sentences.map((sentence) => sentence + '.') : sentences;
}

export type Change = { time?: string; by?: string };
// A version is stored right after its file is written.
const sameSaveMs = 2000;

// newestChange is when a note last changed and who did it. The newest version knows both. listed is the time of the
// file: when that is later, something outside Factory wrote it, and nobody knows who.
export function newestChange(listed?: string, version?: { time: string; who: string; makers?: Maker[] }): Change {
  if (!version || Date.parse(listed ?? '') > Date.parse(version.time) + sameSaveMs) return { time: listed };
  const makers = version.makers ?? [];
  const names = [...new Set([...makers.filter(({ agent }) => !agent).map(({ name }) => name), ...makers.flatMap(({ agent }) => agent ?? [])])];
  // One name out of several unknown ones would read as if that person did it alone.
  const known = names.length > 0 && !names.some(name => [noNames, unknownPerson, unknownAgent].includes(name));
  return { time: version.time, by: known ? list(names.length > 3 ? [...names.slice(0, 2), `${names.length - 2} more`] : names) : undefined };
}
