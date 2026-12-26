// Factory's service worker shows a notification when one of your requests
// finishes, even when no Factory tab is open, and opens Factory when you tap it.
// When Factory's server cannot be reached, it shows a "can't reach Factory" page
// instead of the browser's own error page.

// The cache holds only that page and the files it uses, never app pages, sign-in
// pages or API replies. Change the version when any of these files changes, so the
// new worker stores fresh copies and removes the old cache.
const offlineCache = 'factory-offline-v4';
const offlinePage = '/ui/assets/offline.html';
const offlineFiles = [offlinePage, '/ui/assets/favicon.svg', '/ui/assets/favicon.png', '/ui/assets/InterVariable.woff2', '/ui/assets/offline.css', '/ui/assets/offline.js'];

const storeOfflineFiles = () => caches.open(offlineCache).then((cache) => cache.addAll(offlineFiles));

self.addEventListener('install', (event) => {
  // A failed copy does not stop the worker installing, so notifications keep
  // working; the copy is made again after the next page that loads.
  event.waitUntil(storeOfflineFiles().catch(() => {}).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    const names = await caches.keys();
    await Promise.all(names.filter((name) => name.startsWith('factory-offline-') && name !== offlineCache).map((name) => caches.delete(name)));
    if (self.registration.navigationPreload) await self.registration.navigationPreload.enable();
  })());
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  const url = new URL(request.url);
  if (request.method !== 'GET' || url.origin !== self.location.origin) return;
  // The offline page's own files come from the server when it answers, and from
  // the stored copy when it does not.
  if (offlineFiles.includes(url.pathname) && request.mode !== 'navigate') {
    event.respondWith(fetch(request).catch(async () => (await caches.match(url.pathname, { cacheName: offlineCache })) || Response.error()));
    return;
  }
  if (request.mode !== 'navigate' || !url.pathname.startsWith('/ui/')) return;
  event.respondWith((async () => {
    try {
      const response = (await event.preloadResponse) || await fetch(request);
      event.waitUntil(caches.match(offlinePage, { cacheName: offlineCache }).then((stored) => stored || storeOfflineFiles()).catch(() => {}));
      return response;
    } catch {
      return (await caches.match(offlinePage, { cacheName: offlineCache })) || Response.error();
    }
  })());
});

self.addEventListener('push', (event) => {
  let message;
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
