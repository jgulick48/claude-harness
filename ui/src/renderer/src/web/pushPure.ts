// Framework-free helpers for Web Push, kept pure so they unit-test in node.

export interface AttachRef {
  host: string
  session: string
}

/** A short device description for the subscription list, e.g. "iPhone Safari". */
export function uaLabel(ua: string): string {
  let os = 'Device'
  if (/iPhone/.test(ua)) os = 'iPhone'
  else if (/iPad/.test(ua)) os = 'iPad'
  else if (/Android/.test(ua)) os = 'Android'
  else if (/Macintosh|Mac OS X/.test(ua)) os = 'Mac'
  else if (/Windows/.test(ua)) os = 'Windows'
  else if (/CrOS/.test(ua)) os = 'Chromebook'
  else if (/Linux/.test(ua)) os = 'Linux'
  let browser = 'browser'
  if (/Edg(e|A|iOS)?\//.test(ua)) browser = 'Edge'
  else if (/OPR\/|Opera/.test(ua)) browser = 'Opera'
  else if (/Firefox\/|FxiOS\//.test(ua)) browser = 'Firefox'
  else if (/Chrome\/|CriOS\//.test(ua)) browser = 'Chrome'
  else if (/Safari\//.test(ua)) browser = 'Safari'
  return `${os} ${browser}`
}

/** base64url (padded or not) to bytes, for PushManager.subscribe's applicationServerKey. */
export function urlBase64ToUint8Array(s: string): Uint8Array<ArrayBuffer> {
  const b64 = s.replace(/-/g, '+').replace(/_/g, '/')
  const bin = atob(b64 + '='.repeat((4 - (b64.length % 4)) % 4))
  const out = new Uint8Array(new ArrayBuffer(bin.length))
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

/** "host/session" (session ids look like "$3", so split at the first slash). */
export function parseAttachRef(v: string | null | undefined): AttachRef | null {
  if (!v) return null
  const i = v.indexOf('/')
  if (i <= 0 || i === v.length - 1) return null
  return { host: v.slice(0, i), session: v.slice(i + 1) }
}

/** The `attach` query parameter of a location.search string, if any. */
export function parseAttachParam(search: string): AttachRef | null {
  return parseAttachRef(new URLSearchParams(search).get('attach'))
}

/** pathname + search + hash with `attach` removed, for history.replaceState. */
export function stripAttachParam(loc: { pathname: string; search: string; hash: string }): string {
  const q = new URLSearchParams(loc.search)
  q.delete('attach')
  const s = q.toString()
  // A leading '//' would make replaceState treat the result as a host.
  return loc.pathname.replace(/^\/{2,}/, '/') + (s ? '?' + s : '') + loc.hash
}

/** The service worker's `harness.attach` message, if that is what `data` is. */
export function parseAttachMessage(data: unknown): AttachRef | null {
  if (typeof data !== 'object' || data === null) return null
  const d = data as Record<string, unknown>
  if (d.type !== 'harness.attach' || typeof d.host !== 'string' || typeof d.session !== 'string') return null
  return d.host && d.session ? { host: d.host, session: d.session } : null
}

export type PushSupport = 'ready' | 'denied' | 'unsupported' | 'unsupported-ios' | 'insecure'

export interface PushEnv {
  ua: string
  hasServiceWorker: boolean
  hasPushManager: boolean
  hasNotification: boolean
  secure: boolean
  permission: string // Notification.permission, '' when unavailable
}

/** Whether this browser can turn push on, and if not, why. */
export function pushSupport(e: PushEnv): PushSupport {
  if (!e.secure) return 'insecure'
  if (!e.hasServiceWorker || !e.hasPushManager || !e.hasNotification) {
    // iOS only exposes Web Push to home-screen apps (16.4+).
    return /iPhone|iPad|iPod/.test(e.ua) ? 'unsupported-ios' : 'unsupported'
  }
  return e.permission === 'denied' ? 'denied' : 'ready'
}

/** Minimal pub/sub that holds attach requests until someone subscribes. */
export function createAttachBus(): {
  request(ref: AttachRef): void
  subscribe(cb: (ref: AttachRef) => void): () => void
} {
  const subs = new Set<(ref: AttachRef) => void>()
  let pending: AttachRef[] = []
  return {
    request(ref) {
      if (subs.size === 0) pending.push(ref)
      else for (const cb of [...subs]) cb(ref)
    },
    subscribe(cb) {
      subs.add(cb)
      const queued = pending
      pending = []
      for (const r of queued) cb(r)
      return () => subs.delete(cb)
    }
  }
}
