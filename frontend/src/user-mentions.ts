export type Mention = { kind: 'person' | 'agent'; id: string; name: string };

// Comments supply saved identities. Plain notebook text has no IDs, so never guess between namesakes.
export function mentionMatcher(users: Mention[]) {
  const aliases = new Map<string, Mention | null>();
  for (const user of users) {
    for (const alias of [user.name, user.id]) {
      if (!alias) continue;
      const key = alias.toLowerCase();
      const previous = aliases.get(key);
      aliases.set(key, previous === undefined || (previous?.kind === user.kind && previous.id === user.id) ? user : null);
    }
  }
  const names = [...aliases.keys()].sort((a, b) => b.length - a.length);
  return function* matches(body: string) {
    let end = 0;
    for (const at of body.matchAll(/(?<![^\s([{"'])@/gu)) {
      if (at.index < end) continue;
      const rest = body.slice(at.index + 1);
      const name = names.find(alias => rest.slice(0, alias.length).toLowerCase() === alias &&
        !/^\.?[\p{L}\p{N}\p{M}_@-]/u.test(rest.slice(alias.length)));
      if (!name) continue;
      end = at.index + 1 + name.length;
      const item = aliases.get(name);
      if (item) yield { start: at.index, end, item };
    }
  };
}
