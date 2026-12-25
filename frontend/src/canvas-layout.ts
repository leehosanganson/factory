// Where the cards of a project's canvas stand. The same cards always get the same places, so nobody has to tidy it.

export type CanvasItem = { id: string; w: number; h: number; links: string[] };
export type Place = { x: number; y: number; w: number; h: number };
// A line of the tree has its own way between the cards. One that is over joins two cards the tree put elsewhere.
// A card behind the first column is reached by a lane, the space above its row.
export type Wire = { from: string; to: string; over?: boolean; lane?: Lane };
type Lane = { run: number; rise: number; back?: boolean };
export type CanvasLayout = { places: Map<string, Place>; wires: Wire[]; bounds: Place; start: Place };

const between = 96; // from a card to those it links to
const gap = 24; // between cards beside each other
const apart = 72; // between groups that nothing links
const rows = 5; // cards above each other before a new column

type Block = { w: number; h: number; places: Map<string, Place> };
type Tree = Block & { parent: Map<string, string>; lanes: Map<string, Lane> };

// boxOf moves the places so that the group starts at 0, 0.
function boxOf(places: Map<string, Place>): Block {
  const all = [...places.values()];
  const left = Math.min(...all.map(({ x }) => x));
  const top = Math.min(...all.map(({ y }) => y));
  for (const place of all) { place.x -= left; place.y -= top; }
  return { places, w: Math.max(...all.map(({ x, w }) => x + w)), h: Math.max(...all.map(({ y, h }) => y + h)) };
}

type Branch = { w: number; h: number; place: (places: Map<string, Place>, x: number, y: number) => void };

// tree puts the card with the most links in the middle and the cards it leads to left and right of it. Every card has its
// own space for what it leads to, so the lines between them do not cross.
function tree(group: CanvasItem[], near: Map<string, Set<string>>): Tree {
  const byID = new Map(group.map((item) => [item.id, item]));
  const root = group.reduce((best, item) => near.get(item.id)!.size > near.get(best.id)!.size ? item : best);
  // A card belongs to the first card that leads to it, step by step from the middle.
  const next = new Map<string, string[]>([[root.id, []]]);
  for (const [id, found] of next) for (const to of near.get(id)!) if (!next.has(to)) { next.set(to, []); found.push(to); }

  const parent = new Map([...next].flatMap(([id, found]) => found.map((to): [string, string] => [to, id])));
  const lanes = new Map<string, Lane>();

  // stack puts branches above each other. Cards that lead nowhere share columns when there are many.
  const stack = (ids: string[], side: 1 | -1): Branch => {
    const ends = ids.filter((id) => !next.get(id)!.length);
    const parts = ids.filter((id) => next.get(id)!.length).map((id) => branch(id, side));
    if (ends.length) parts.push(columns(ends.map((id) => byID.get(id)!), side, lanes));
    const h = parts.reduce((sum, part) => sum + part.h, 0) + gap * (parts.length - 1);
    return {
      w: Math.max(...parts.map(({ w }) => w)), h,
      place(places, x, y) { for (const part of parts) { part.place(places, x, y); y += part.h + gap; } },
    };
  };
  // x is the side of a branch that is nearest to the middle.
  const branch = (id: string, side: 1 | -1): Branch => {
    const { w, h } = byID.get(id)!;
    const rest = stack(next.get(id)!, side);
    const tall = Math.max(h, rest.h);
    return {
      w: w + between + rest.w, h: tall,
      place(places, x, y) {
        places.set(id, { x: side > 0 ? x : x - w, y: y + (tall - h) / 2, w, h });
        rest.place(places, x + side * (w + between), y + (tall - rest.h) / 2);
      },
    };
  };
  const places = new Map([[root.id, { x: -root.w / 2, y: -root.h / 2, w: root.w, h: root.h }]]);
  const first = next.get(root.id)!;
  const sides: { side: 1 | -1; size: number; ids: string[] }[] = [{ side: 1, size: 0, ids: [] }, { side: -1, size: 0, ids: [] }];
  // Branches with a link between them stay on one side, so that line does not run behind the card in the middle.
  const owner = new Map<string, string>();
  const own = (id: string, top: string) => { owner.set(id, top); for (const to of next.get(id)!) own(to, top); };
  for (const id of first) own(id, id);
  const placed = new Set<string>();
  for (const start of first) {
    if (placed.has(start)) continue;
    const bundle = [start];
    placed.add(start);
    for (const top of bundle) for (const [id, of] of owner) if (of === top) for (const to of near.get(id)!) {
      const other = owner.get(to);
      if (other && !placed.has(other)) { placed.add(other); bundle.push(other); }
    }
    const into = first.length < 3 || sides[0].size <= sides[1].size ? sides[0] : sides[1];
    into.ids.push(...bundle);
    for (const id of bundle) into.size += next.get(id)!.length ? branch(id, 1).h : byID.get(id)!.h;
  }
  for (const { side, ids } of sides) if (ids.length) {
    const all = stack(ids, side);
    all.place(places, side * (root.w / 2 + between), -all.h / 2);
  }
  return { ...boxOf(places), parent, lanes };
}

function columns(items: CanvasItem[], side: 1 | -1, lanes: Map<string, Lane>): Branch {
  const each = Math.ceil(items.length / Math.ceil(items.length / rows));
  const parts: { items: CanvasItem[]; w: number }[] = [];
  for (let start = 0; start < items.length; start += each) {
    const part = items.slice(start, start + each);
    parts.push({ items: part, w: Math.max(...part.map(({ w }) => w)) });
  }
  // The rows of all columns line up, so the space between two rows is free from side to side.
  const tall = parts[0].items.map((_, row) => Math.max(...parts.map(({ items: part }) => part[row]?.h ?? 0)));
  return {
    w: parts.reduce((sum, { w }) => sum + w, 0) + gap * (parts.length - 1), h: tall.reduce((sum, h) => sum + h, 0) + gap * (tall.length - 1),
    place(places, x, y) {
      const first = x;
      for (const part of parts) {
        let top = y;
        part.items.forEach(({ id, w, h }, row) => {
          places.set(id, { x: side > 0 ? x : x - w, y: top + (tall[row] - h) / 2, w, h });
          if (x !== first) lanes.set(id, { run: Math.abs(x - first), rise: (tall[row] + gap) / 2 });
          top += tall[row] + gap;
        });
        x += side * (part.w + gap);
      }
    },
  };
}

// grid puts the cards without a link beside each other, in the order they came.
function grid(items: CanvasItem[], width: number): Block {
  const places = new Map<string, Place>();
  let x = 0, y = 0, height = 0;
  for (const { id, w, h } of items) {
    if (x && x + w > width) { x = 0; y += height + gap; height = 0; }
    places.set(id, { x, y, w, h });
    x += w + gap;
    height = Math.max(height, h);
  }
  return boxOf(places);
}

// layCanvas places every card. shape is the width of the screen for each unit of its height.
export function layCanvas(items: CanvasItem[], shape: number): CanvasLayout {
  const near = new Map(items.map(({ id }) => [id, new Set<string>()]));
  const wires: Wire[] = [];
  for (const { id, links } of items) for (const to of links) {
    if (to === id || !near.has(to) || near.get(id)!.has(to)) continue;
    near.get(id)!.add(to);
    near.get(to)!.add(id);
    wires.push({ from: id, to });
  }
  const seen = new Set<string>();
  const groups: CanvasItem[][] = [];
  const byID = new Map(items.map((item) => [item.id, item]));
  for (const item of items) {
    if (seen.has(item.id)) continue;
    const group = [item.id];
    seen.add(item.id);
    for (let at = 0; at < group.length; at++) for (const id of near.get(group[at])!) if (!seen.has(id)) { seen.add(id); group.push(id); }
    groups.push(group.map((id) => byID.get(id)!));
  }
  const trees = groups.filter((group) => group.length > 1).sort((a, b) => b.length - a.length).map((group) => tree(group, near));
  for (const { parent, lanes } of trees) for (const wire of wires) {
    if (!parent.has(wire.from) && !parent.has(wire.to)) continue;
    const back = parent.get(wire.from) === wire.to;
    const lane = lanes.get(back ? wire.from : wire.to);
    if (!back && parent.get(wire.to) !== wire.from) wire.over = true;
    else if (lane) wire.lane = { ...lane, back };
  }
  const blocks: Block[] = [...trees];
  const loose = groups.filter((group) => group.length === 1).flat();
  const area = blocks.reduce((sum, { w, h }) => sum + (w + apart) * (h + apart), 0) + loose.reduce((sum, { w, h }) => sum + (w + gap) * (h + gap), 0);
  const width = Math.max(...blocks.map(({ w }) => w), ...loose.map(({ w }) => w), Math.sqrt(area * shape), 0);
  if (loose.length) blocks.push(grid(loose, width));
  const places = new Map<string, Place>();
  let x = 0, y = 0, height = 0, right = 0;
  for (const block of blocks) {
    if (x && x + block.w > width) { x = 0; y += height + apart; height = 0; }
    for (const [id, place] of block.places) places.set(id, { ...place, x: place.x + x, y: place.y + y });
    x += block.w + apart;
    right = Math.max(right, x - apart);
    height = Math.max(height, block.h);
  }
  const first = blocks[0];
  return { places, wires, bounds: { x: 0, y: 0, w: right, h: y + height }, start: { x: 0, y: 0, w: first?.w ?? 0, h: first?.h ?? 0 } };
}

// wirePath is the curve from one card to another, from the sides that face each other. A line that is over and not short
// may run behind other cards, so it is drawn faint.
export function wirePath(a: Place, b: Place, { over = false, lane }: Pick<Wire, 'over' | 'lane'> = {}) {
  if (lane) {
    const [from, to] = lane.back ? [b, a] : [a, b];
    const side = to.x > from.x ? 1 : -1;
    const x1 = side > 0 ? from.x + from.w : from.x, y1 = from.y + from.h / 2;
    const x2 = side > 0 ? to.x : to.x + to.w, y2 = to.y + to.h / 2;
    const x = x2 - side * lane.run, y = y2 - lane.rise, bend = (x1 + x) / 2, turn = x2 - side * gap / 2;
    const d = `M${x1} ${y1}C${bend} ${y1} ${bend} ${y} ${x} ${y}H${x2 - side * gap}C${turn} ${y} ${turn} ${y2} ${x2} ${y2}`;
    return lane.back ? { d, x: x1, y: y1, faint: false } : { d, x: x2, y: y2, faint: false };
  }
  const across = b.x >= a.x + a.w || a.x >= b.x + b.w;
  if (across) {
    const right = b.x > a.x;
    const x1 = right ? a.x + a.w : a.x, y1 = a.y + a.h / 2;
    const x2 = right ? b.x : b.x + b.w, y2 = b.y + b.h / 2;
    const bend = (right ? 1 : -1) * Math.max(24, Math.abs(x2 - x1) / 2);
    return { d: `M${x1} ${y1}C${x1 + bend} ${y1} ${x2 - bend} ${y2} ${x2} ${y2}`, x: x2, y: y2, faint: over };
  }
  const down = b.y > a.y;
  const x1 = a.x + a.w / 2, y1 = down ? a.y + a.h : a.y;
  const x2 = b.x + b.w / 2, y2 = down ? b.y : b.y + b.h;
  const bend = (y2 - y1) / 2;
  // Cards of one column stand close, so a line past others goes around their side.
  if (Math.abs(y2 - y1) > gap + 1) {
    const side = Math.max(a.x + a.w, b.x + b.w), ya = a.y + a.h / 2, yb = b.y + b.h / 2;
    return { d: `M${a.x + a.w} ${ya}C${side + 40} ${ya} ${side + 40} ${yb} ${b.x + b.w} ${yb}`, x: b.x + b.w, y: yb, faint: over };
  }
  return { d: `M${x1} ${y1}C${x1} ${y1 + bend} ${x2} ${y2 - bend} ${x2} ${y2}`, x: x2, y: y2, faint: false };
}
