import { describe, expect, it } from 'vitest'
import {
  createAttachBus,
  parseAttachMessage,
  parseAttachParam,
  parseAttachRef,
  pushSupport,
  stripAttachParam,
  uaLabel,
  urlBase64ToUint8Array,
  type PushEnv
} from './pushPure'

describe('uaLabel', () => {
  it.each([
    [
      'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1',
      'iPhone Safari'
    ],
    [
      'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Mobile Safari/537.36',
      'Android Chrome'
    ],
    [
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36',
      'Mac Chrome'
    ],
    [
      'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15',
      'Mac Safari'
    ],
    ['Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:125.0) Gecko/20100101 Firefox/125.0', 'Windows Firefox'],
    [
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 Edg/124.0.0.0',
      'Windows Edge'
    ],
    ['', 'Device browser']
  ])('%#', (ua, want) => expect(uaLabel(ua)).toBe(want))
})

describe('urlBase64ToUint8Array', () => {
  it('decodes base64url without padding', () => {
    expect(Array.from(urlBase64ToUint8Array('-_8'))).toEqual([0xfb, 0xff])
    expect(Array.from(urlBase64ToUint8Array('AQID'))).toEqual([1, 2, 3])
  })
  it('accepts padding and round-trips a 65-byte key', () => {
    const bytes = Uint8Array.from({ length: 65 }, (_, i) => (i * 7) & 0xff)
    const b64 = btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_')
    expect(Array.from(urlBase64ToUint8Array(b64.replace(/=+$/, '')))).toEqual(Array.from(bytes))
    expect(Array.from(urlBase64ToUint8Array(b64))).toEqual(Array.from(bytes))
  })
})

describe('attach parsing', () => {
  it('splits at the first slash (session ids contain $)', () => {
    expect(parseAttachRef('devbox/$3')).toEqual({ host: 'devbox', session: '$3' })
    expect(parseAttachParam('?attach=devbox%2F%243&x=1')).toEqual({ host: 'devbox', session: '$3' })
  })
  it('rejects malformed values', () => {
    for (const v of [null, '', 'nohost', '/s', 'h/']) expect(parseAttachRef(v)).toBeNull()
    expect(parseAttachParam('')).toBeNull()
  })
  it('strips only the attach parameter', () => {
    expect(stripAttachParam({ pathname: '/', search: '?attach=a%2Fb', hash: '' })).toBe('/')
    expect(stripAttachParam({ pathname: '//', search: '?attach=a%2Fb', hash: '' })).toBe('/')
    expect(stripAttachParam({ pathname: '/x', search: '?attach=a%2Fb&k=v', hash: '#h' })).toBe('/x?k=v#h')
  })
  it('parses service worker messages', () => {
    expect(parseAttachMessage({ type: 'harness.attach', host: 'h', session: '$1' })).toEqual({ host: 'h', session: '$1' })
    expect(parseAttachMessage({ type: 'other', host: 'h', session: '$1' })).toBeNull()
    expect(parseAttachMessage({ type: 'harness.attach', host: 'h' })).toBeNull()
    expect(parseAttachMessage({ type: 'harness.attach', host: '', session: 's' })).toBeNull()
    expect(parseAttachMessage('x')).toBeNull()
    expect(parseAttachMessage(null)).toBeNull()
  })
})

describe('createAttachBus', () => {
  it('replays requests made before the first subscriber, then delivers live', () => {
    const bus = createAttachBus()
    bus.request({ host: 'a', session: '$1' })
    const got: string[] = []
    const off = bus.subscribe((r) => got.push(`${r.host}/${r.session}`))
    bus.request({ host: 'b', session: '$2' })
    expect(got).toEqual(['a/$1', 'b/$2'])
    off()
    bus.request({ host: 'c', session: '$3' })
    const again: string[] = []
    bus.subscribe((r) => again.push(r.host))
    expect(again).toEqual(['c'])
  })
})

describe('pushSupport', () => {
  const base: PushEnv = {
    ua: 'Mac Chrome',
    hasServiceWorker: true,
    hasPushManager: true,
    hasNotification: true,
    secure: true,
    permission: 'default'
  }
  it('classifies the environment', () => {
    expect(pushSupport(base)).toBe('ready')
    expect(pushSupport({ ...base, permission: 'granted' })).toBe('ready')
    expect(pushSupport({ ...base, permission: 'denied' })).toBe('denied')
    expect(pushSupport({ ...base, secure: false })).toBe('insecure')
    expect(pushSupport({ ...base, hasPushManager: false })).toBe('unsupported')
    expect(pushSupport({ ...base, hasPushManager: false, ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4)' })).toBe(
      'unsupported-ios'
    )
  })
})
