// Called from a native timer, not a page timer (hidden pages can be throttled).
// Wry evaluation returns synchronously, so collect the last completed read.
((origin, epoch) => {
  if (location.origin !== origin || location.pathname === '/ui/invite') return '';
  let state = window.__factoryInbox;
  if (state?.epoch !== epoch) state = window.__factoryInbox = { epoch };
  const result = state.result;
  state.result = undefined;
  if (!state.busy) {
    state.busy = true;
    fetch(origin + '/ui/api/v1/notifications?limit=100', {
      mode: 'same-origin', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
      signal: AbortSignal.timeout(15000),
    }).then(async response => {
      if (response.status === 401 || response.status === 403) {
        state.after = undefined;
        return;
      }
      if (!response.ok) return;
      const { notifications } = await response.json();
      const entries = notifications ?? [];
      const latest = entries[0]?.id ?? 0;
      // The first read establishes a baseline. A memory server can restart at 1.
      if (state.after !== undefined) {
        const after = latest < state.after ? 0 : state.after;
        state.result = JSON.stringify(entries.slice(0, 100).filter(item => item.id > after)
          .map(item => ({ status: item.status, link: origin + '/ui/#request/' + item.thread_id })));
      }
      state.after = latest;
    }).catch(() => {}).finally(() => { state.busy = false; });
  }
  return typeof result === 'string' && result.length <= 32768 ? result : '';
})
