import { splitHead } from './page-types.js';
// The names of page files, and the titles and links made from them. The rule is ValidPagePath, and pageFileName is
// PageFileName, in internal/projectsfolder/page_name.go.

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

// isPicturePath is true for a file of the notebook that is one of its pictures.
export function isPicturePath(path: string): boolean {
  const stem = /^pages\/([^/]+)\.(?:png|jpe?g|webp|gif)$/i.exec(path)?.[1];
  return !!stem && validName(stem);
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

// pageTitle names a page from its text as the server does: the first "# " heading, or the file name. A file
// name without spaces or capitals, such as house-plan.md, is made readable.
export function pageTitle(file: string, text: string): string {
  for (const line of splitHead(text)[1].split('\n')) {
    if (line.startsWith('# ') && line.slice(2).trim()) return line.slice(2).trim();
  }
  const stem = file.split('/').pop()!.replace(/\.md$/, '');
  if (!/^[a-z0-9][a-z0-9._-]{0,79}$/.test(stem)) return stem;
  const words = stem.replace(/[-_]/g, ' ').trim().split(/\s+/).filter(Boolean);
  if (!words.length) return 'Untitled page';
  return [words[0][0].toUpperCase() + words[0].slice(1), ...words.slice(1)].join(' ');
}

// linkedPage is the file of the notebook page an address names, or null for any other address. The name is checked again
// once it is decoded, so an encoded slash or colon cannot name anything but a page beside this one. linkedFile in
// internal/projectsfolder/notebook_search.go reads addresses the same way.
export function linkedPage(address: string): string | null {
  // A # starts a place in the page, unless it is part of the page's own name.
  const before = address.split('#', 1)[0];
  let name = (/\.md$/i.test(address) && !/\.md$/i.test(before) ? address : before).replace(/^\.\//, '');
  if (/[/\\?:]/.test(name)) return null;
  try {
    name = decodeURIComponent(name);
  } catch {
    // A percent sign that is not part of a code stands for itself.
  }
  name = name.normalize('NFC');
  return /^[^./\\?:\p{Cc}][^/\\?:\p{Cc}]*\.md$/iu.test(name) ? name : null;
}

// Only a sibling file can be a picture, even after decoding the Markdown address.
export function linkedPicture(address: string): string | null {
  let file = address.replace(/^\.\//, '');
  try {
    file = decodeURIComponent(file);
  } catch {
    // As with a page link, a bare percent sign stands for itself.
  }
  file = file.normalize('NFC');
  const stem = /^(.*)\.(?:png|jpe?g|webp|gif)$/i.exec(file)?.[1];
  return stem && validName(stem) ? file : null;
}

// pageLink is the Markdown of a link to a page. A label cannot hold square brackets, and an address cannot hold a space
// or a bracket on its own.
export function pageLink(page: { file: string; title: string }): string {
  const label = (page.title || page.file).replace(/\[/g, '(').replace(/\]/g, ')').replace(/\s+/g, ' ').trim().slice(0, 200);
  return `[${label}](${encodeURIComponent(page.file).replace(/\(/g, '%28').replace(/\)/g, '%29')})`;
}
