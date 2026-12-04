// Browser glue for Web Push (docs/WEB.md, Notifications). Pure parts live in pushPure.ts.
import { createAttachBus, parseAttachMessage, parseAttachParam, pushSupport, stripAttachParam, uaLabel, urlBase64ToUint8Array, type PushSupport } from './pushPure'

export const attachBus = createAttachBus()

let active = false
/** Whether this device has a live push subscription (the push will alert; skip the in-page one). */
export function pushActive(): boolean {
  return active
}

export function currentSupport(): PushSupport {
  return pushSupport({
    ua: navigator.userAgent,
    hasServiceWorker: 'serviceWorker' in navigator,
    hasPushManager: 'PushManager' in window,
    hasNotification: 'Notification' in window,
    secure: window.isSecureContext,
    permission: 'Notification' in window ? Notification.permission : ''
  })
}

async function registration(): Promise<ServiceWorkerRegistration> {
  return (await navigator.serviceWorker.getRegistration('/')) ?? (await navigator.serviceWorker.register('/sw.js', { scope: '/' }))
}

async function localSubscription(): Promise<PushSubscription | null> {
  if (!('serviceWorker' in navigator) || !('PushManager' in window)) return null
  const reg = await navigator.serviceWorker.getRegistration('/')
  return reg ? reg.pushManager.getSubscription() : null
}

/** Registers the service worker, wires attach requests and learns whether push is on. Call once at boot. */
export function initPush(): void {
  const first = parseAttachParam(location.search)
  if (first) {
    history.replaceState(history.state, '', stripAttachParam(location))
    attachBus.request(first)
  }
  if (!('serviceWorker' in navigator)) return
  navigator.serviceWorker.addEventListener('message', (e) => {
    const ref = parseAttachMessage(e.data)
    if (ref) attachBus.request(ref)
  })
  navigator.serviceWorker
    .register('/sw.js', { scope: '/' })
    .then(() => localSubscription())
    .then((s) => {
      active = s !== null && Notification.permission === 'granted'
    })
    .catch(() => {})
}

export interface PushInfo {
  publicKey: string
  subscribed: { id: string; label: string; created: string }[]
}

async function api(method: string, path: string, body?: unknown): Promise<Response> {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? { accept: 'application/json' } : { accept: 'application/json', 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  if (!res.ok) throw new Error((await res.text().catch(() => '')).trim() || `${path}: ${res.status}`)
  return res
}

export async function fetchPushInfo(): Promise<PushInfo> {
  return (await (await api('GET', '/api/push')).json()) as PushInfo
}

export async function thisDeviceSubscribed(): Promise<boolean> {
  return (await localSubscription()) !== null
}

/** Must be called from a click handler (iOS needs the user gesture for the permission prompt). */
export async function enablePush(): Promise<void> {
  const perm = await Notification.requestPermission()
  if (perm !== 'granted') throw new Error('Notification permission was not granted')
  const info = await fetchPushInfo()
  const reg = await registration()
  await navigator.serviceWorker.ready
  let sub = await reg.pushManager.getSubscription()
  sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: urlBase64ToUint8Array(info.publicKey) })
  await api('POST', '/api/push/subscribe', { ...sub.toJSON(), label: uaLabel(navigator.userAgent) })
  active = true
}

export async function disablePush(): Promise<void> {
  const sub = await localSubscription()
  active = false
  if (!sub) return
  const endpoint = sub.endpoint
  await sub.unsubscribe().catch(() => false)
  await api('POST', '/api/push/unsubscribe', { endpoint })
}

export async function sendTestPush(): Promise<{ sent: number; failed: number }> {
  return (await (await api('POST', '/api/push/test', {})).json()) as { sent: number; failed: number }
}
