export type PageLink = { supports_backlog?: boolean; has_more?: boolean; next_cursor?: string; next_sequence?: number; snapshot_sequence?: number };
export type ThreadPagination = { page: PageLink; ids?: string[]; depth?: number; expired?: boolean };
export type ThreadReadMode = 'reset' | 'older' | 'quiet';

// Only Load older tickets increases the depth. A refresh can look one page further
// for open tickets that moved down. It takes only those from that page, so the next
// refresh reads it again only while one of them is still there.
export async function readPages<T extends { id: string }>(previous: ThreadPagination, mode: ThreadReadMode, read: (after?: PageLink) => Promise<PageLink & { threads?: T[] }>, sequence = false) {
  const depth = mode === 'quiet' ? previous.depth ?? 0 : 0;
  const ids = new Set(mode === 'older' ? previous.ids : []);
  const threads: T[] = [];
  let after = mode === 'older' ? previous.page : undefined;
  const cursors = new Set([after?.next_cursor]);
  let open: PageLink | undefined;
  for (;;) {
    const { threads: rows = [], ...page } = await read(after);
    for (const row of rows) {
      if (open && !previous.ids?.includes(row.id)) continue;
      threads.push(row);
      ids.add(row.id);
    }
    if (!page.has_more) return result(open ?? page);
    const advances = sequence
      ? page.snapshot_sequence && page.next_sequence && (!after || page.next_sequence < (after.next_sequence ?? 0))
      : page.next_cursor && !cursors.has(page.next_cursor);
    if (!advances || !rows.length) throw new Error('Invalid ticket page link. Refresh and try again.');
    cursors.add(page.next_cursor);
    if (open) return result(open);
    if (threads.length >= depth) {
      if (!depth || previous.ids?.every(id => ids.has(id))) return result(page);
      open = page;
    }
    after = page;
  }

  function result(page: PageLink) {
    return { threads, pagination: { page, ids: [...ids], depth: mode === 'older' ? ids.size : depth } };
  }
}
