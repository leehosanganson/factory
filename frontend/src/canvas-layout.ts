// Where the cards of a project's canvas stand: where people put them, and otherwise where the links between them say.
// The same cards always get the same places.

export type CanvasItem = { id: string; w: number; h: number; links: string[] };
export type Place = { x: number; y: number; w: number; h: number };
// A line of the tree has its own way between the cards. One that is over joins two cards the tree put elsewhere.
// A card behind the first column is reached by a lane, the space above its row. Between cards that people put somewhere
// there is no tree, so a line is free to go the short way, and it is over when it runs behind another card.
export type Wire = { from: string; to: string; over?: boolean; lane?: Lane; free?: boolean };
type Lane = { run: number; rise: number; back?: boolean };
export type Point = { x: number; y: number };
// start is what a canvas too large to read at once shows first.
export type CanvasLayout = { places: Map<string, Place>; wires: Wire[]; bounds: Place; start: Place };

const between = 96; // from a card to those it links to
const gap = 32; // between cards beside each other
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

// linksOf joins each pair of cards once, whichever of them has the link.
function linksOf(items: CanvasItem[]) {
  const near = new Map(items.map(({ id }) => [id, new Set<string>()]));
  const wires: Wire[] = [];
  for (const { id, links } of items) for (const to of links) {
    if (to === id || !near.has(to) || near.get(id)!.has(to)) continue;
    near.get(id)!.add(to);
    near.get(to)!.add(id);
    wires.push({ from: id, to });
  }
  return { near, wires };
}

// layCanvas places every card. shape is the width of the screen for each unit of its height.
export function layCanvas(items: CanvasItem[], shape: number): CanvasLayout {
  const { near, wires } = linksOf(items);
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

const reach = 480; // how far up or down a new card may stand from the one it is linked with
const least = 1100; // the width of a row of new cards, when the others stand in a narrower space

const around = (places: Place[]): Place => {
  const x = Math.min(...places.map((one) => one.x)), y = Math.min(...places.map((one) => one.y));
  return { x, y, w: Math.max(...places.map((one) => one.x + one.w)) - x, h: Math.max(...places.map((one) => one.y + one.h)) - y };
};
const clear = (a: Place, b: Place) => a.x >= b.x + b.w + gap || b.x >= a.x + a.w + gap || a.y >= b.y + b.h + gap || b.y >= a.y + a.h + gap;

// beside is the free spot right or left of a card that is nearest to its middle, if there is one within reach.
function beside(card: Place, { w, h }: CanvasItem, all: Place[]): Place | undefined {
  const middle = Math.round(card.y + (card.h - h) / 2);
  const spots = [card.x + card.w + between, card.x - between - w].flatMap((x) => {
    const others = all.filter((one) => one.x < x + w + gap && x < one.x + one.w + gap);
    return [middle, ...others.flatMap((one) => [one.y + one.h + gap, one.y - gap - h])]
      .map((y) => ({ x, y, w, h })).filter((spot) => others.every((one) => clear(one, spot)));
  });
  const far = (spot: Place) => Math.abs(spot.y - middle);
  const best = spots.reduce<Place | undefined>((one, other) => !one || far(other) < far(one) ? other : one, undefined);
  return best && far(best) <= reach ? best : undefined;
}

// placeCanvas leaves the cards that have a saved place where they are. Any other goes beside a card it is linked with, or
// below them all. Without a saved place it is layCanvas.
export function placeCanvas(items: CanvasItem[], saved: Map<string, Point>, shape: number): CanvasLayout {
  if (!items.some(({ id }) => saved.has(id))) return layCanvas(items, shape);
  const { near, wires } = linksOf(items);
  const places = new Map<string, Place>();
  for (const { id, w, h } of items) {
    const at = saved.get(id);
    if (at) places.set(id, { x: at.x, y: at.y, w, h });
  }
  // By name, so a note that somebody else changes does not move a new card.
  const rest = items.filter(({ id }) => !places.has(id)).sort((a, b) => a.id < b.id ? -1 : 1);
  const linked = (id: string) => [...near.get(id)!].filter((to) => places.has(to)).sort();
  let last: Place | undefined;
  while (rest.length) {
    const next = rest.findIndex(({ id }) => linked(id).length);
    const [item] = rest.splice(Math.max(next, 0), 1);
    const all = [...places.values()];
    let spot: Place | undefined;
    for (const id of linked(item.id)) spot ??= beside(places.get(id)!, item, all);
    if (!spot) {
      const { x, y, w, h } = around(all);
      const right: Place | undefined = last && { x: last.x + last.w + gap, y: last.y, w: item.w, h: item.h };
      spot = right && right.x + right.w <= x + Math.max(w, least) && all.every((one) => clear(one, right)) ? right
        : { x, y: y + h + (last ? gap : apart), w: item.w, h: item.h };
      last = spot;
    }
    places.set(item.id, spot);
  }
  for (const wire of wires) {
    wire.free = true;
    wire.over = isBehind(curveOf(places.get(wire.from)!, places.get(wire.to)!), wire, places);
  }
  const hub = items.reduce((best, item) => near.get(item.id)!.size > near.get(best.id)!.size ? item : best);
  return { places, wires, bounds: around([...places.values()]), start: places.get(hub.id)! };
}

type Curve = [Point, Point, Point, Point];

// curveOf joins the sides of two cards that have the most space between them.
function curveOf(a: Place, b: Place): Curve {
  const across = Math.max(b.x - a.x - a.w, a.x - b.x - b.w), down = Math.max(b.y - a.y - a.h, a.y - b.y - b.h);
  if (across >= down) {
    const side = b.x + b.w / 2 > a.x + a.w / 2 ? 1 : -1;
    const from = { x: side > 0 ? a.x + a.w : a.x, y: a.y + a.h / 2 }, to = { x: side > 0 ? b.x : b.x + b.w, y: b.y + b.h / 2 };
    const bend = side * Math.max(24, across / 2);
    return [from, { x: from.x + bend, y: from.y }, { x: to.x - bend, y: to.y }, to];
  }
  const side = b.y > a.y ? 1 : -1;
  const from = { x: a.x + a.w / 2, y: side > 0 ? a.y + a.h : a.y }, to = { x: b.x + b.w / 2, y: side > 0 ? b.y : b.y + b.h };
  const bend = side * Math.max(24, down / 2);
  return [from, { x: from.x, y: from.y + bend }, { x: to.x, y: to.y - bend }, to];
}

// isBehind tells whether a line runs behind a card that is not one of its own two.
function isBehind(curve: Curve, { from, to }: Pick<Wire, 'from' | 'to'>, places: Map<string, Place>) {
  const { x, y, w, h } = around(curve.map((point) => ({ ...point, w: 0, h: 0 })));
  const near = [...places].filter(([id, one]) => id !== from && id !== to && one.x < x + w && x < one.x + one.w && one.y < y + h && y < one.y + one.h);
  if (!near.length) return false;
  const steps = Math.ceil((w + h) / 6);
  const at = (t: number, key: 'x' | 'y') => curve[0][key] * (1 - t) ** 3 + 3 * curve[1][key] * t * (1 - t) ** 2 + 3 * curve[2][key] * t ** 2 * (1 - t) + curve[3][key] * t ** 3;
  for (let step = 0; step <= steps; step++) {
    const px = at(step / steps, 'x'), py = at(step / steps, 'y');
    if (near.some(([, one]) => px > one.x && px < one.x + one.w && py > one.y && py < one.y + one.h)) return true;
  }
  return false;
}

// freePath is the line between two cards while one of them moves.
export function freePath(a: Place, b: Place, wire: Pick<Wire, 'from' | 'to'>, places: Map<string, Place>) {
  return pathOf(a, b, isBehind(curveOf(a, b), wire, places));
}
function pathOf(a: Place, b: Place, faint = false) {
  const [from, one, two, to] = curveOf(a, b);
  return { d: `M${from.x} ${from.y}C${one.x} ${one.y} ${two.x} ${two.y} ${to.x} ${to.y}`, x: to.x, y: to.y, faint };
}

// wirePath is the curve from one card to another, from the sides that face each other. A line that is over and not short
// may run behind other cards, so it is drawn faint.
export function wirePath(a: Place, b: Place, { over = false, lane, free }: Pick<Wire, 'over' | 'lane' | 'free'> = {}) {
  if (free) return pathOf(a, b, over);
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
