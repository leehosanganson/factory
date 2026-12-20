// Wry doesn't await promises. Only the first evaluation starts an HTTP read;
// native follow-ups collect its result without page timers or an IPC bridge.
((origin, epoch, collect) => {
  if (location.origin !== origin || location.pathname === '/ui/invite') return 'skip';
  const previous = window.__factoryInbox;
  if (collect) return previous?.epoch === epoch ? previous.result : 'skip';
  const state = window.__factoryInbox = {
    epoch, after: previous?.epoch === epoch ? previous.after : undefined, result: 'pending',
  };
  fetch(origin + '/ui/api/v1/notifications?limit=100', {
    mode: 'same-origin', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
    signal: AbortSignal.timeout(15000),
  }).then(async response => {
    if (response.status === 401 || response.status === 403) state.after = undefined;
    if (!response.ok) throw new Error();
    const { notifications } = await response.json();
    const entries = notifications ?? [];
    const latest = entries[0]?.id ?? 0;
    // The first read establishes a baseline. A memory server can restart at 1.
    const after = latest < state.after ? 0 : state.after;
    const result = JSON.stringify(entries.slice(0, 100).filter(item => item.id > after)
      .map(item => ({ status: item.status, link: origin + '/ui/#request/' + item.thread_id })));
    state.after = latest;
    state.result = result.length <= 32768 ? result : 'error';
  }).catch(() => { state.result = 'error'; });
  return 'pending';
})
