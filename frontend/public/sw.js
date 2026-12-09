// Factory's service worker shows a notification when one of your requests
// finishes, even when no Factory tab is open, and opens Factory when you tap it.
self.addEventListener('push', (event) => {
  let message = {};
  try { message = event.data ? event.data.json() : {}; } catch { message = { body: event.data ? event.data.text() : '' }; }
  event.waitUntil(self.registration.showNotification(message.title || 'Factory', {
    body: message.body || '',
    tag: message.tag || undefined,
    icon: '/ui/assets/icon-192.png',
    data: { url: message.url || '/ui/' },
  }));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  // Only Factory's own pages are opened.
  const target = new URL(event.notification.data && event.notification.data.url || '/ui/', self.location.origin);
  const url = target.origin === self.location.origin ? target.href : new URL('/ui/', self.location.origin).href;
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windows) => {
    for (const client of windows) {
      if (new URL(client.url).pathname.startsWith('/ui') && 'focus' in client) return client.focus();
    }
    return self.clients.openWindow(url);
  }));
});
