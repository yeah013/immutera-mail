// 立言邮 PWA Service Worker：仅缓存应用外壳与静态资源，绝不缓存 /api 邮件内容。
const VERSION = 'immutera-shell-v1.10.1';
const CORE = [
  '/',
  '/index.html',
  '/manifest.webmanifest',
  '/favicon.svg',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/icons/icon-maskable-512.png',
  '/icons/apple-touch-icon.png',
  '/icons/badge-72.png',
  '/assets/brand.css?v=1.10.1',
  '/assets/theme.js?v=1.10.1',
  '/assets/pwa.js?v=1.10.1',
  '/assets/login.js?v=1.10.1',
  '/assets/admin.js?v=1.10.1',
  '/assets/mail.js?v=1.10.1',
  '/assets/contacts.js?v=1.10.1',
  '/assets/calendar.js?v=1.10.1',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(VERSION).then((cache) => cache.addAll(CORE)).then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) => Promise.all(
      keys.filter((k) => k.startsWith('immutera-') && k !== VERSION).map((k) => caches.delete(k))
    )).then(() => self.clients.claim())
  );
});

function isNetworkOnly(url) {
  return url.pathname.startsWith('/api/')
    || url.pathname.startsWith('/jmap/')
    || url.pathname.startsWith('/.well-known/')
    || url.pathname.startsWith('/scim/')
    || url.pathname === '/healthz'
    || url.pathname === '/sw.js'
    || url.pathname === '/c'
    || url.pathname.startsWith('/c/');
}

function isStaticAsset(url) {
  return url.pathname.startsWith('/assets/')
    || url.pathname.startsWith('/icons/')
    || url.pathname === '/favicon.svg'
    || url.pathname === '/manifest.webmanifest';
}

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin || isNetworkOnly(url)) return;

  // 页面导航：联网优先并刷新外壳，断网回退缓存的应用入口
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req).then((res) => {
        if (res && res.ok) {
          const copy = res.clone();
          caches.open(VERSION).then((cache) => cache.put('/index.html', copy)).catch(() => {});
        }
        return res;
      }).catch(async () => {
        const cache = await caches.open(VERSION);
        return (await cache.match('/index.html')) || (await cache.match('/')) || Response.error();
      })
    );
    return;
  }

  // 静态资源：缓存优先，未命中再联网并写入缓存；带版本查询串的资源不可变
  if (isStaticAsset(url)) {
    event.respondWith(
      caches.match(req, { ignoreSearch: false }).then((hit) => {
        if (hit) return hit;
        return fetch(req).then((res) => {
          if (res && res.ok && res.type === 'basic') {
            const copy = res.clone();
            caches.open(VERSION).then((cache) => cache.put(req, copy)).catch(() => {});
          }
          return res;
        });
      })
    );
  }
});

self.addEventListener('push', (event) => {
  let data = {};
  try {
    data = event.data ? event.data.json() : {};
  } catch (e) {
    if (event.data) data = { body: event.data.text() };
  }
  // 管理员远程擦除：清除全部站点缓存与离线外壳，并通知已打开页面清理本地会话存储
  if (data.type === 'wipe' || data.action === 'wipe') {
    event.waitUntil((async () => {
      try {
        const keys = await caches.keys();
        await Promise.all(keys.filter((k) => k.startsWith('immutera-')).map((k) => caches.delete(k)));
      } catch (e) { /* ignore */ }
      try {
        if (self.indexedDB && indexedDB.databases) {
          const dbs = await indexedDB.databases();
          await Promise.all(dbs.map((db) => db.name ? new Promise((res) => {
            const req = indexedDB.deleteDatabase(db.name);
            req.onsuccess = req.onerror = req.onblocked = () => res();
          }) : Promise.resolve()));
        }
      } catch (e) { /* ignore */ }
      try {
        const list = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
        for (const client of list) client.postMessage({ type: 'im-wipe', reason: data.body || '' });
      } catch (e) { /* ignore */ }
      try {
        await self.registration.showNotification('立言邮 · 设备已擦除', {
          body: data.body || '管理员已远程注销本设备上的邮箱缓存，请重新登录。',
          icon: '/icons/icon-192.png', badge: '/icons/badge-72.png', tag: 'immutera-wipe',
          requireInteraction: true, data: { url: '/' },
        });
      } catch (e) { /* ignore */ }
    })());
    return;
  }
  const title = data.title || '新邮件 · 立言邮';
  const options = {
    body: data.body || '你收到一封新邮件',
    icon: data.icon || '/icons/icon-192.png',
    badge: data.badge || '/icons/badge-72.png',
    tag: data.tag || undefined,
    renotify: !!data.tag,
    lang: 'zh-CN',
    vibrate: [90, 40, 90],
    data: { url: data.url || '/#/mail' },
  };
  event.waitUntil(self.registration.showNotification(title, options));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const target = new URL((event.notification.data && event.notification.data.url) || '/#/mail', self.location.origin).href;
  event.waitUntil((async () => {
    const list = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of list) {
      if (client.url.startsWith(self.location.origin)) {
        try { if ('navigate' in client) await client.navigate(target); } catch (e) { /* 导航失败时仅聚焦现有窗口 */ }
        return client.focus();
      }
    }
    return self.clients.openWindow(target);
  })());
});


