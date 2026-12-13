// Crude's notification worker. It shows nothing by itself and caches
// nothing: the page asks it to show notifications, and it sends a click on
// one back to the page.

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (event) => event.waitUntil(self.clients.claim()));

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const key = event.notification.data && event.notification.data.key;
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    const client = windows.find((c) => c.focused) || windows[0];
    if (client) {
      await client.focus();
      client.postMessage({ type: 'activated', key: key || '' });
    } else {
      await self.clients.openWindow(self.registration.scope);
    }
  })());
});
