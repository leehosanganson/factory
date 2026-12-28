// faceInitials gives every avatar two letters so faces tell apart: the first letters of the first two words (Claude Code is
// CC, Mira Chen is MC). One word gives the first two letters for agents and the first and last for people.
// A word split by case counts as two (OpenCode is OC),
// and an email address uses only the part before @ (mira.chen@example.com is MC).
export function faceInitials(name: string, agent = false) {
  const words = name.trim().replace(/@.*$/, '').split(/[\s._-]+|(?<=\p{Ll})(?=\p{Lu})/u).filter(Boolean);
  const first = (word: string) => Array.from(word)[0] ?? '';
  if (words.length > 1) return (first(words[0]) + first(words[1])).toUpperCase();
  const letters = Array.from(words[0] ?? '');
  if (agent) return letters.slice(0, 2).join('').toUpperCase();
  return (letters.length > 1 ? letters[0] + letters[letters.length - 1] : letters.join('')).toUpperCase();
}

// agentMarks gives each agent its own letters: the ones the admin chose, or else letters of its name that no other agent has.
export function agentMarks(agents: { label: string; initials?: string }[]) {
  const marks = new Map<string, string>();
  for (const { label, initials } of agents) if (initials) marks.set(label, initials);
  for (const { label } of agents) {
    if (marks.has(label)) continue;
    const usual = faceInitials(label, true);
    const first = Array.from(usual)[0] ?? '';
    const letters = Array.from(label.toUpperCase()).filter(letter => /[\p{L}\p{N}]/u.test(letter)).slice(1);
    const taken = new Set(marks.values());
    marks.set(label, [usual, ...letters.map(letter => first + letter), ...Array.from({ length: 8 }, (_, index) => first + (index + 2))].find(mark => !taken.has(mark)) ?? usual);
  }
  return marks;
}
