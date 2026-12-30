/* global document, getComputedStyle, innerWidth, innerHeight, Node, requestAnimationFrame, Path2D */
const screens = {
  'Ticket page': ['#request/plain/page', '.ticket-body'],
  'Ticket pop-up': ['#request/plain', '.ticket-body'],
  Board: ['#threads-title', '[data-thread-id="plain"]'],
  Inbox: ['#inbox-title', '.notice-row'],
  Project: ['#project/market', '#project-title'],
  'New ticket': ['#threads-title', '.request-composer'],
};

async function sample(page, server, assets, screen) {
  const { mockTickets, agents, self } = await server.ssrLoadModule('/e2e/tickets-mock.ts');
  const { awkwardRows } = await server.ssrLoadModule('/e2e/awkward-samples.ts');
  const { project } = await server.ssrLoadModule('/e2e/projects-mock.ts');
  const rows = awkwardRows().filter(r => ['plain', 'started', 'question', 'review-plain', 'stopped'].includes(r.id))
    .map(row => ({ ...row, project: 'market' }));
  const notices = rows.slice(2).map(({ id, title, status, created_at }, i) => ({ id: i + 1, thread_id: id, title, status, created_at }));
  await page.route('**/*', route => {
    const path = new URL(route.request().url()).pathname;
    const file = path === '/ui' ? 'index.html' : path.replace('/ui/assets/', '');
    const asset = assets.find(a => a.fileName === file);
    if (asset) return route.fulfill({ body: asset.code ?? asset.source, contentType: file.endsWith('.js') ? 'text/javascript' : file.endsWith('.css') ? 'text/css' : 'text/html' });
    if (['InterVariable.woff2', 'favicon.svg'].includes(file)) return route.fulfill({ path: 'public/' + file });
    return route.abort();
  });
  await mockTickets(page, rows);
  const answers = {
    setup: { required: false },
    'api/v1/threads?**': { threads: rows, has_more: false },
    'api/v1/threads/plain/entries**': { entries: [], has_more: false },
    'api/v1/templates': { templates: [] },
    session: { authenticated: true, principal_id: self, role: 'submitter', csrf: 'mock', execution_ready: true, agents, repositories: ['market'] },
    'api/v1/project-groups': { editable: true, projects: [project('market', 'Market stall', ['market'])] },
    'api/v1/project-groups/market/canvas': { editable: true, places: [] },
    'api/v1/notifications**': { notifications: notices, has_more: false },
    'api/v1/folder/notebooks': { notebooks: [] },
  };
  for (const [path, json] of Object.entries(answers)) await page.route('**/ui/' + path, route => route.fulfill({ json }));
  const [hash, ready] = screens[screen];
  await page.clock.setFixedTime(new Date('2026-06-12T12:00:00Z'));
  await page.goto('https://factory.invalid/ui' + hash);
  await page.addStyleTag({ content: '*, *::before, *::after, *::backdrop { animation:none!important; transition:none!important; caret-color:transparent!important }' });
  if (screen === 'New ticket') await page.locator('#new-request').click();
  await page.locator(ready).first().waitFor();
  await page.evaluate(async () => {
    await document.fonts.ready;
    await new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)));
  });
}

// Runs in Chromium. Measure text by line so a different line breaker cannot move words.
function measure(icons) {
  const px = parseFloat;
  const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
  function paint(css) {
    canvas.clearRect(0, 0, 1, 1);
    canvas.fillStyle = css;
    canvas.fillRect(0, 0, 1, 1);
    const [r, g, b, opacity] = Array.from(canvas.getImageData(0, 0, 1, 1).data, n => n / 255);
    return opacity ? [{ type: 'SOLID', color: { r, g, b, a: 1 }, opacity, visible: true }] : [];
  }
  function box(rect, parent) {
    return { x: rect.x - parent.x, y: rect.y - parent.y, width: rect.width, height: rect.height };
  }
  function label(text, rect, parent, style) {
    const fontSize = px(style.fontSize), height = px(style.lineHeight) || fontSize * 1.2;
    const bounds = box(rect, parent);
    return { type: 'TEXT', name: text, text, ...bounds, y: bounds.y + (bounds.height - height) / 2, height,
      fontFamily: style.fontFamily.split(',')[0].replaceAll('"', ''), fontWeight: Number(style.fontWeight), fontSize,
      letterSpacing: { value: px(style.letterSpacing) || 0, unit: 'PIXELS' }, lineHeight: { value: height, unit: 'PIXELS' }, textAutoResize: 'WIDTH_AND_HEIGHT', fills: paint(style.color) };
  }
  function visit(el, parent) {
    const s = getComputedStyle(el), rect = el.getBoundingClientRect();
    if ((s.display === 'contents' || el.matches('.peek-layer')) && s.display !== 'none') {
      return { type: 'FRAME', name: el.classList[0] || el.localName, width: parent.width, height: parent.height, clipsContent: false,
        children: Array.from(el.children, child => visit(child, parent)).filter(Boolean) };
    }
    if (!rect.width || !rect.height || s.visibility !== 'visible' || !Number(s.opacity) || s.clipPath === 'inset(50%)' || el.matches('.visually-hidden, script, style')) return;
    const icon = icons[el.querySelector(':scope > path')?.getAttribute('d')];
    const name = icon ? 'Icon/' + icon : el.classList[0] || el.getAttribute('aria-label') || el.localName;
    const children = [];
    const node = { type: 'FRAME', name, ...box(rect, parent), opacity: Number(s.opacity), children,
      clipsContent: s.overflowX !== 'visible', fills: paint(s.backgroundColor), cornerRadius: px(s.borderRadius) || 0 };
    if (el.matches('.count-badge[data-count]')) children.push({ ...label(el.dataset.count, rect, rect, s), textAlignHorizontal: 'CENTER', textAutoResize: 'NONE' });
    if (el.matches('summary:not(:has(svg))')) children.push({ part: 'Icon/Next', x: 4, y: (rect.height - 16) / 2, width: 16, height: 16 });
    if (el.matches('.sheet-handle, .peek-handle')) {
      const handle = getComputedStyle(el, '::before'), width = px(handle.width), height = px(handle.height);
      children.push({ type: 'RECTANGLE', name: 'Handle', width, height, x: (rect.width - width) / 2, y: (rect.height - height) / 2, cornerRadius: px(handle.borderRadius), fills: paint(handle.backgroundColor) });
    }
    if (el.matches('.brand')) {
      const size = px(getComputedStyle(el, '::before').width);
      children.push({ part: 'Logo', x: px(s.paddingLeft), y: (rect.height - size) / 2, width: size, height: size });
    }
    if (el.matches('svg') && el.querySelector('path')) {
      const ctx = document.createElement('canvas').getContext('2d');
      ctx.canvas.width = ctx.canvas.height = 48;
      ctx.scale(2, 2);
      ctx.lineCap = ctx.lineJoin = 'round';
      for (const path of el.querySelectorAll('path')) {
        const style = getComputedStyle(path), shape = new Path2D(path.getAttribute('d'));
        ctx.lineWidth = px(style.strokeWidth);
        if (style.stroke !== 'none') { ctx.strokeStyle = style.stroke; ctx.stroke(shape); }
        if (style.fill !== 'none') { ctx.fillStyle = style.fill; ctx.fill(shape, 'evenodd'); }
      }
      return { ...node, png: ctx.canvas.toDataURL().split(',')[1], part: icon && name, fallback: name };
    }
    if (s.boxShadow !== 'none') {
      node.effects = Array.from(s.boxShadow.matchAll(/(rgba?[(][^)]+[)]) ([^,]+)/g), ([, css, sizes]) => {
        const [x, y, radius, spread] = sizes.split(' ').map(px), fill = paint(css)[0];
        return { type: sizes.includes('inset') ? 'INNER_SHADOW' : 'DROP_SHADOW', offset: { x, y }, radius, spread, color: { ...fill?.color, a: fill?.opacity ?? 0 }, visible: true };
      });
    }
    if (el.matches('button, input, textarea, select, article, [data-face], .status-chip, dialog, [role=menu], [role=dialog], .project-row')) node.fallback = name;
    if (s.borderWidth.endsWith('px') && !s.borderWidth.includes(' ')) {
      if (px(s.borderWidth)) node.strokes = paint(s.borderTopColor).map(fill => ({ ...fill, weight: px(s.borderWidth), align: 'INSIDE' }));
    } else for (const side of ['Top', 'Bottom', 'Left', 'Right']) {
      const size = px(s['border' + side + 'Width']);
      if (size) children.push({ type: 'RECTANGLE', name: side, fills: paint(s['border' + side + 'Color']),
        x: side === 'Right' ? rect.width - size : 0, y: side === 'Bottom' ? rect.height - size : 0,
        width: ['Top', 'Bottom'].includes(side) ? rect.width : size, height: ['Left', 'Right'].includes(side) ? rect.height : size });
    }
    for (const child of el.childNodes) {
      if (child.nodeType === Node.ELEMENT_NODE) {
        if (el.matches('details:not([open])') && !child.matches('summary')) continue;
        const layer = visit(child, rect);
        if (layer) children.push(layer);
      } else if (child.nodeType === Node.TEXT_NODE && child.data.trim()) {
        const range = document.createRange();
        range.selectNodeContents(child);
        let start = 0;
        for (const line of Array.from(range.getClientRects())) {
          let end = start;
          while (end < child.length) {
            range.setStart(child, end);
            range.setEnd(child, end + 1);
            if (range.getBoundingClientRect().y > line.y + 1) break;
            end++;
          }
          let text = child.data.slice(start, end).trimEnd();
          if ((s.textOverflow === 'ellipsis' && line.right > rect.right + 1) ||
              (px(s.webkitLineClamp) && end < child.length && line.bottom + px(s.lineHeight) > rect.bottom + 1)) {
            canvas.font = s.font;
            while (text && canvas.measureText(text + '…').width > rect.right - line.x) text = text.slice(0, -1);
            text += '…';
          }
          if (text) children.push(label(text, line, rect, s));
          start = end;
        }
      }
    }
    if (el.matches('input,textarea') && (el.value || el.placeholder)) {
      const style = el.value ? s : getComputedStyle(el, '::placeholder');
      children.push(label(el.value || el.placeholder, { x: rect.x + px(s.paddingLeft), y: rect.y + px(s.paddingTop), width: rect.width, height: px(s.lineHeight) }, rect, style));
    }
    if (children.length === 1 && children[0].text && el.scrollWidth <= el.clientWidth) node.clipsContent = false;
    if (s.display.includes('flex') && children.length && ['row', 'column'].includes(s.flexDirection)) {
      const row = s.flexDirection === 'row', gap = px(row ? s.columnGap : s.rowGap) || 0;
      let pos = px(row ? s.paddingLeft : s.paddingTop);
      if (children.every(c => {
        const fits = Math.abs(pos - (row ? c.x : c.y)) < .1 && Math.abs((row ? c.y : c.x) - px(row ? s.paddingTop : s.paddingLeft)) < .1;
        pos += gap + (row ? c.width : c.height);
        return fits;
      })) Object.assign(node, { layoutMode: row ? 'HORIZONTAL' : 'VERTICAL', itemSpacing: gap, paddingLeft: px(s.paddingLeft), paddingTop: px(s.paddingTop), paddingRight: px(s.paddingRight), paddingBottom: px(s.paddingBottom) });
    }
    if (el.matches('.ticket, .project-row, input, textarea, [data-face]')) {
      node.skin = el.matches('.ticket') ? (el.matches('.is-selected') ? 'Ticket/Selected' : 'Ticket/Rest')
        : el.matches('.project-row') ? 'List-row' : el.dataset.kind || 'Field/Rest';
    }
    if (el.matches('.status-chip[data-status]')) node.skin = 'Chip/' + el.dataset.status;
    if (el.matches('button') && children.length === 1 && children[0].text && node.fills.length) {
      node.skin = (el.matches('.secondary') ? 'Secondary' : 'Main') + (el.disabled ? '/Disabled' : '/Rest');
    }
    if (s.position === 'fixed' && !el.matches(':modal')) {
      overlays.push({ ...node, x: rect.x, y: rect.y });
      return;
    }
    if (el.matches(':modal')) {
      const backdrop = { type: 'RECTANGLE', name: 'Backdrop', x: 0, y: 0, width: innerWidth, height: innerHeight, fills: paint(getComputedStyle(el, '::backdrop').backgroundColor) };
      overlays.push(backdrop, { ...node, x: rect.x, y: rect.y });
      return;
    }
    return node;
  }
  const overlays = [];
  const root = document.documentElement;
  return { height: root.scrollHeight, fills: paint(getComputedStyle(root).backgroundColor), children: [visit(document.body, { x: 0, y: 0 }), ...overlays] };
}

export async function captureScreens(browser, server, graph, assets, { layerId, image, recordInstanceOverride }, filter) {
  const sheet = graph.addPage('Screens');
  const { icons } = await server.ssrLoadModule('/src/icons.tsx');
  const paths = Object.fromEntries(Object.entries(icons).map(([key, d]) => [d, key]));
  const missing = new Set();
  let y = 0;
  for (const screen of filter ? filter.split(',') : Object.keys(screens)) {
    if (!Object.hasOwn(screens, screen)) throw Error(`Unknown screen: ${screen}`);
    let x = 0, tallest = 0;
    for (const width of [1440, 390]) for (const theme of ['light', 'dark']) {
      const name = `${screen} ${width} ${theme}`;
      const height = width === 390 ? 844 : 900;
      const page = await browser.newPage({ viewport: { width, height }, colorScheme: theme, reducedMotion: 'reduce', serviceWorkers: 'block', timezoneId: 'UTC' });
      page.setDefaultTimeout(5000);
      try {
        await sample(page, server, assets, screen);
        const layout = await page.evaluate(measure, paths);
        if (process.env.LIBRARY_PICTURES) await page.screenshot({ path: `${process.env.LIBRARY_PICTURES}/${name}.png`, fullPage: true });
        const frame = graph.createNode('FRAME', sheet.id, { name, width, height: layout.height, x, y, fills: layout.fills, clipsContent: true });
        function add(parent, { type, part, skin, png, fallback, children, ...props }) {
          if (png) props.fills = image(Buffer.from(png, 'base64'));
          if (part) {
            const id = layerId(`${theme}/${part.toLowerCase()}`);
            const scale = props.width / (graph.getNode(id).width - 10);
            graph.createInstance(id, parent.id, png ? props : { name: part, x: props.x - 5 * scale, y: props.y - 5 * scale, width: props.width + 10 * scale, height: props.height + 10 * scale });
            return;
          }
          if (skin && !graph.getNode(layerId(theme + '/' + skin.toLowerCase()))) skin = null;
          if (fallback && !skin) missing.add(fallback);
          // The gallery's non-button samples include baked-in words. Override their paint
          // with the measured box and keep the real content editable above the instance.
          const { fills, strokes, effects, ...geometry } = props;
          const layer = graph.createNode(type, parent.id, skin ? { ...geometry, layoutMode: 'NONE' } : props);
          if (skin) {
            // A missing fill is inherited from the gallery (including its sample words).
            if (!fills.length) fills.push({ type: 'SOLID', color: { r: 0, g: 0, b: 0, a: 1 }, visible: true, opacity: 0 });
            const instance = graph.createInstance(layerId(theme + '/' + skin.toLowerCase()), layer.id,
              { name: skin, width: props.width, height: props.height, cornerRadius: props.cornerRadius, fills, strokes: strokes ?? [], effects: effects ?? [] });
            const [label] = graph.getChildren(instance.id);
            if (label) {
              const text = { ...children[0], textAlignHorizontal: 'LEFT' };
              delete text.type;
              graph.updateNode(label.id, text);
              recordInstanceOverride(graph, label.id, Object.keys(text));
              return;
            }
          }
          for (const child of children ?? []) add(layer, child);
        }
        for (const child of layout.children) add(frame, child);
        if (layout.height > height) graph.createNode('RECTANGLE', frame.id, { name: 'Window ends', width, height: 1, y: height, visible: false });
        tallest = Math.max(tallest, layout.height);
        x += width + 80;
      } catch (cause) {
        throw Error(`Could not copy ${name}: ${cause.message}`, { cause });
      } finally {
        await page.close();
      }
    }
    y += tallest + 120;
  }
  console.log('Named groups:', [...missing].sort().join(', '));
}
