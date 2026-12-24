// The names of page files. The rule is ValidPagePath, and pageFileName is PageFileName, in
// internal/projectsfolder/page_name.go.

// kept matches the characters a page name may hold. An invisible one is kept only where it is part of an emoji.
const kept = /(?<=\p{So}(?:\u{fe0f}|[\u{1f3fb}-\u{1f3ff}])*)\u{200d}(?=\p{So})|(?<=\p{So})\u{fe0f}|\u{fe0f}(?=\u{20e3})|(?![\p{Default_Ignorable_Code_Point}\u{2800}/\\:*?"<>|])[ \p{L}\p{M}\p{N}\p{P}\p{S}]/gu;
// earlier is the first rule. A page that has such a name stays readable.
const earlier = /^[a-z0-9][a-z0-9._-]{0,79}\.md$/;
const reserved = /^(?:con|prn|aux|nul|conin\$|conout\$|(?:com|lpt)[0-9\u00b9\u00b2\u00b3])[ .]*(?:\.|$)/i;
const secret = /^id_|\.env|\.pem|\.npmrc/i;
const maxCharacters = 120;
const maxBytes = 200;

const keep = (name: string) => (name.match(kept) ?? []).join('');
const bytes = (name: string) => new TextEncoder().encode(name).length;

// validName checks a file name without its .md.
function validName(name: string): boolean {
  return name !== '' && Array.from(name).length <= maxCharacters && bytes(name) <= maxBytes && name === name.normalize('NFC') && name === keep(name)
    && !/^[. ~-]|[. ]$/.test(name) && !reserved.test(name) && !secret.test(`${name}.md`);
}

// isPagePath is true for a file of the notebook that is one of its pages.
export function isPagePath(path: string): boolean {
  const file = /^pages\/([^/]+\.md)$/.exec(path)?.[1];
  return !!file && (validName(file.slice(0, -3)) || earlier.test(file) && !secret.test(file));
}

function clean(title: string): string {
  const words = title.replace(/:(?= |$)/g, '').replace(/[/\\|:]/g, '-');
  return keep(keep(words)).normalize('NFC').replace(/ +/g, ' ').trim().replace(/^[. ~-]+/, '');
}

function shorten(name: string, number: string): string {
  const characters = Array.from(name).slice(0, maxCharacters - number.length);
  while (bytes(characters.join('')) > maxBytes - number.length) characters.pop();
  return characters.join('').replace(/[. \u{200d}]+$/u, '') || 'Untitled';
}

// pageFileName is the file name of a new page with this title. Attempt 2 and later add a number, for when the name is taken.
export function pageFileName(title: string, attempt = 1): string {
  const number = attempt > 1 ? ` ${attempt}` : '';
  const words = clean(title.normalize('NFC').replace(/\s+/g, ' ').trim().replace(/\.md$/i, ''));
  const name = [words, `Page ${words}`].map((option) => shorten(option, number) + number).find(validName) ?? `Untitled${number}`;
  return `${name}.md`;
}
