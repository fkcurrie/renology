// Renology Solar Kiosk Service Worker — PWA installability support.
// Leaves live telemetry APIs, HTML navigations, and camera MSE streams untouched.
self.addEventListener('install', (event) => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (
    event.request.method === 'GET' &&
    url.origin === self.location.origin &&
    (url.pathname === '/icon-192.png' || url.pathname === '/icon-512.png')
  ) {
    event.respondWith(fetch(event.request, { credentials: 'same-origin' }));
  }
});
