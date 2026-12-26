import { useLayoutEffect, type CSSProperties } from 'react';

// Separate bits choose the landscape and stamp, so projects in the same colour can still look different.
function seed(id: string) {
  let hash = 2166136261;
  for (const char of id) hash = Math.imul(hash ^ char.codePointAt(0)!, 16777619);
  return hash >>> 0;
}

const hues = [226, 193, 158, 42, 21, 315, 266, 345, 176, 206];
export const projectHue = (id: string) => hues[(seed(id) >>> 8) % hues.length];

// The directory is shared by the sidebar and cards (including portals).
// Allocate each colour once before reusing it, independent of display order.
export function useProjectPalette(ids: (string | undefined)[]) {
  const keys = ids.flatMap(id => id ? [seed(id)] : []).sort((a, b) => a - b).join(',');
  useLayoutEffect(() => {
    if (!keys) return;
    const root = document.documentElement.style;
    const hashes = keys.split(',').map(Number);
    const used = new Set<number>();
    for (const hash of hashes) {
      if (used.size === hues.length) used.clear();
      let index = (hash >>> 8) % hues.length;
      while (used.has(index)) index = (index + 3) % hues.length;
      used.add(index);
      root.setProperty(`--project-${hash}`, String(hues[index]));
    }
    return () => { for (const hash of hashes) root.removeProperty(`--project-${hash}`); };
  }, [keys]);
}

export function hueStyle(id: string) {
  const h = `var(--project-${seed(id)}, ${projectHue(id)})`;
  return {
    '--hue-ink': `light-dark(hsl(${h} 62% 26%), hsl(${h} 75% 84%))`,
    '--hue-fill': `light-dark(hsl(${h} 72% 92%), hsl(${h} 42% 18%))`,
    '--hue-edge': `light-dark(hsl(${h} 54% 37%), hsl(${h} 55% 69%))`,
    '--mark': `hsl(${h} 47% 41%)`,
  } as CSSProperties;
}

const glyphs = [
  'M2 18 9 6l4 7 3-5 6 10H2ZM7 10l2 1 2-1',
  'M3 14C9 14 9 4 16 6q4 1 5 5c-6-3-5 7-12 7q-4 0-6-4Z',
  'M6 17C0 7 13 7 20 3c0 11-3 18-14 14ZM4 21l10-10',
  'M3 15h18M6 19h12M7 15a5 5 0 0 1 10 0M12 3v3M4 7l2 2m14-2-2 2',
  'M12 17 4 8l8-6 8 6-8 9ZM4 8h16M12 2v15q0 5-6 4',
  'M3 16h18l-4 4H7ZM11 13H4l7-10Zm4-8 5 8h-5Z',
  'M4 9h13v4a6.5 6 0 0 1-13 0Zm13 1q8 0 1 5M8 3v2m5-2v2',
  'M3 18V7m18 11V7M3 9q9 9 18 0M3 16h18M8 13v3m8-3v3',
  'M3 12 12 3l9 9m-3-3v11H6V9m4 11v-6h4v6',
  'M4 19Q6 4 17 4l3 3-9 11ZM5 19l10-9M10 14h6',
  'M3 10h18l-9 10Zm0 0 4-6h10l4 6M9 10l3-6 3 6-3 10Z',
  'M5 5h14v3H5zm2 3v7a5 5 0 0 0 10 0V8M7 13h10',
  'M3 17q5-13 9 0t9-10M3 10q4-8 8 0t10-6',
  'M4 12c0-11 16-11 16 0s-16 11-16 0ZM10 10l6-2-2 6-6 2Z',
  'M5 17a3 2 0 1 0 6 0V6l8-2v11a3 2 0 1 1-6 0q0-2 6-2M5 17q0-2 6-2',
  'M12 3q2 8 9 9-7 1-9 9-2-8-9-9 7-1 9-9Z',
  'M4 15Q2 9 9 10q4-11 10 1 6 5-2 5H6Zm4 4h8',
  'M12 20q-3-4-9-3V5q6 0 9 4 3-4 9-4v12q-6-1-9 3Zm0 0V9',
  'M12 3 5 12h3l-4 5h16l-4-5h3ZM12 17v4',
  'M3 9h18v11H3Zm3 0 3-4h6l3 4m-3 5a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  'M3 12h18M6 12l2 8h8l2-8M8 8l4-5 4 5',
  'M5 20V5h14v15ZM5 15l4-4 4 4 2-2 4 4M14 8h1',
  'M4 10q8-13 16 0ZM6 10v7m6-7v7m6-7v7M3 20h18',
  'M12 21V4M7 6l5-3 5 3M4 10q0 6 8 6 8 0 8-6l-8-3Z',
];

export function ProjectMark({ id, name, size, path }: { id: string; name: string; size?: number; path?: string }) {
  return <span className="project-tile project-picture project-stamp" style={{ ...hueStyle(id), width: size, height: size }} title={name} aria-hidden="true">
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round">
      <path d={path || glyphs[(seed(id) >>> 8) % glyphs.length]}/>
    </svg>
  </span>;
}