// Renology Solar Kiosk Service Worker — PWA installability + RFC 8291 Web Push.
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
    event.respondWith(fetch(event.request, { credentials: 'include' }));
  }
});

self.addEventListener('push', (event) => {
  let data = {
    id: '',
    title: 'Renology Solar Alert',
    body: 'New power or system alert from your cottage solar monitor.',
    url: '/?alerts=1',
    icon: '/icon-192.png',
    badge: '/icon-192.png',
    tag: 'renology-alert',
    category: 'system',
    severity: 'info',
    timestamp: new Date().toISOString()
  };

  try {
    if (event.data) {
      const parsed = event.data.json();
      if (parsed && typeof parsed === 'object') {
        data = Object.assign(data, parsed);
      }
    }
  } catch (_) {
    if (event.data) {
      data.body = event.data.text();
    }
  }

  const isCritical = data.severity === 'critical';
  const tag = data.tag || 'renology-alert';
  const nowMs = Date.now();
  const MAX_TRAY_CRITICAL_AGE_MS = 24 * 60 * 60 * 1000;
  const options = {
    body: data.body,
    icon: data.icon || '/icon-192.png',
    badge: data.badge || '/icon-192.png',
    tag,
    renotify: true,
    requireInteraction: isCritical,
    vibrate: isCritical ? [250, 100, 250, 100, 350] : [180, 80, 180],
    data: {
      url: data.url || '/?alerts=1',
      id: data.id || '',
      category: data.category || '',
      severity: data.severity || 'info',
      timestamp: data.timestamp || new Date(nowMs).toISOString()
    }
  };

  event.waitUntil(
    self.registration.getNotifications().then((existing) => {
      for (const prev of existing) {
        const prevData = prev.data || {};
        const prevCritical = prevData.severity === 'critical';
        const prevTs = prevData.timestamp ? Date.parse(prevData.timestamp) : 0;
        const prevStale = !prevTs || (nowMs - prevTs) > MAX_TRAY_CRITICAL_AGE_MS;
        // Replace same-topic notifications and clear prior non-critical or stale
        // alerts so the phone shade never banks up old notifications over time.
        if (prev.tag === tag || !prevCritical || prevStale) {
          prev.close();
        }
      }
      return self.registration.showNotification(data.title, options);
    }).then(() =>
      self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windowClients) => {
        for (const client of windowClients) {
          try {
            client.postMessage({ type: 'RENOLOGY_PUSH', payload: data });
          } catch (_) {}
        }
      }).catch(() => {})
    )
  );
});

self.addEventListener('message', (event) => {
  if (event.data && event.data.type === 'RENOLOGY_CLEAR_PUSH_TRAY') {
    event.waitUntil(
      self.registration.getNotifications().then((existing) => {
        for (const n of existing) n.close();
      }).catch(() => {})
    );
  }
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const notifData = event.notification.data || {};
  const targetUrl = notifData.url || '/?alerts=1';
  const absoluteTarget = new URL(targetUrl, self.location.origin).href;

  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windowClients) => {
      for (const client of windowClients) {
        if (client.url.startsWith(self.location.origin) && 'focus' in client) {
          try {
            client.postMessage({ type: 'RENOLOGY_OPEN_ALERTS', id: notifData.id || '' });
          } catch (_) {}
          return client.focus();
        }
      }
      if (self.clients.openWindow) {
        return self.clients.openWindow(absoluteTarget);
      }
    })
  );
});
