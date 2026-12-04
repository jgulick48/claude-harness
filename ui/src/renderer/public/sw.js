// Web Push service worker (docs/WEB.md, Notifications). Plain JS, no build step.
// It deliberately has no fetch handler and no cache: the app sits behind a
// login that redirects, and a cached copy could outlive a sign-out.

self.addEventListener('install', () => self.skipWaiting())
self.addEventListener('activate', (event) => event.waitUntil(self.clients.claim()))

self.addEventListener('push', (event) => {
  let data = {}
  try {
    data = event.data ? event.data.json() : {}
  } catch {
    data = { body: event.data ? event.data.text() : '' }
  }
  // iOS requires every push to show a notification, so always show one.
  const title = data.title || 'Claude Harness'
  event.waitUntil(
    self.registration.showNotification(title, {
      body: data.body || '',
      tag: data.tag || undefined,
      data: { host: data.host || '', session: data.session || '' },
      icon: '/icon-192.png',
      badge: '/favicon-32.png'
    })
  )
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const { host, session } = event.notification.data || {}
  event.waitUntil(
    (async () => {
      const wins = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      const win = wins.find((c) => new URL(c.url).origin === self.location.origin)
      if (win) {
        await win.focus()
        if (host && session) win.postMessage({ type: 'harness.attach', host, session })
        return
      }
      const q = host && session ? '/?attach=' + encodeURIComponent(host + '/' + session) : '/'
      await self.clients.openWindow(q)
    })()
  )
})
