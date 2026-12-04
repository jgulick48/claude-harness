import { useCallback, useEffect, useState } from 'react'
import {
  currentSupport,
  disablePush,
  enablePush,
  fetchPushInfo,
  sendTestPush,
  thisDeviceSubscribed,
  type PushInfo
} from './web/push'

/** Web build only: turn Web Push on or off for this device (docs/WEB.md, Notifications). */
export function PushDialog({ onClose }: { onClose: () => void }): React.JSX.Element {
  const support = currentSupport()
  const [info, setInfo] = useState<PushInfo | null>(null)
  const [here, setHere] = useState<boolean | null>(null)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<{ text: string; error: boolean } | null>(null)

  const refresh = useCallback(async (): Promise<void> => {
    try {
      const [i, h] = await Promise.all([fetchPushInfo(), support === 'ready' || support === 'denied' ? thisDeviceSubscribed() : false])
      setInfo(i)
      setHere(h)
    } catch (e) {
      setMsg({ text: (e as Error).message, error: true })
    }
  }, [support])
  useEffect(() => {
    void refresh()
  }, [refresh])

  const run = (fn: () => Promise<string | void>): void => {
    setBusy(true)
    setMsg(null)
    fn()
      .then((text) => text && setMsg({ text, error: false }))
      .catch((e: Error) => setMsg({ text: e.message, error: true }))
      .finally(() => {
        setBusy(false)
        void refresh()
      })
  }

  const others = info ? info.subscribed.length - (here ? 1 : 0) : 0
  const state = support === 'ready' ? (here ? 'on' : 'off') : support
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div
        className="modal prompt-dialog"
        role="dialog"
        aria-label="Notifications"
        onKeyDown={(e) => e.key === 'Escape' && onClose()}
      >
        <h2>Notifications</h2>
        <p className="help">
          Get a push notification on this device when a Claude session needs you, even when the app is closed.
        </p>
        <p data-testid="push-state" data-state={state}>
          {support === 'insecure' && 'Notifications need a secure (HTTPS) connection to the server.'}
          {support === 'unsupported-ios' &&
            'This browser can’t receive push notifications. On iPhone and iPad, first use Share → Add to Home Screen, then open Harness from the home screen (iOS 16.4 or later).'}
          {support === 'unsupported' && 'This browser doesn’t support push notifications.'}
          {support === 'denied' &&
            'Notifications are blocked for this site. Re-enable them in the browser’s site settings (or in the system settings for the app on iOS and Android), then reopen this dialog.'}
          {support === 'ready' && here === null && 'Checking…'}
          {support === 'ready' && here === true && 'Notifications are on for this device.'}
          {support === 'ready' && here === false && 'Notifications are off for this device.'}
        </p>
        {support === 'ready' && info && (
          <p className="help" data-testid="push-others">
            {others > 0 ? `${others} other device${others === 1 ? '' : 's'} on your account ${others === 1 ? 'has' : 'have'} notifications on.` : 'No other devices on your account have notifications on.'}
          </p>
        )}
        {msg && (
          <p className={msg.error ? 'form-error' : 'help'} role={msg.error ? 'alert' : 'status'} data-testid="push-msg">
            {msg.text}
          </p>
        )}
        <div className="modal-actions">
          {support === 'ready' && here === false && (
            <button type="button" className="btn primary" disabled={busy} onClick={() => run(async () => void (await enablePush()))}>
              Turn on for this device
            </button>
          )}
          {support === 'ready' && here === true && (
            <>
              <button
                type="button"
                className="btn"
                disabled={busy}
                onClick={() =>
                  run(async () => {
                    const r = await sendTestPush()
                    return `Sent to ${r.sent} device${r.sent === 1 ? '' : 's'}${r.failed ? `, ${r.failed} failed` : ''}.`
                  })
                }
              >
                Send test notification
              </button>
              <button type="button" className="btn" disabled={busy} onClick={() => run(async () => void (await disablePush()))}>
                Turn off for this device
              </button>
            </>
          )}
          <button type="button" className="btn" autoFocus onClick={onClose}>
            Close
          </button>
        </div>
      </div>
    </div>
  )
}
