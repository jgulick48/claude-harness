/** Web-only extras, present only in the browser build (`window.harnessWeb`). */
export interface WebMe {
  user: string
  method: 'local' | 'oidc'
  sshPublicKey: string
  version: string
}

export interface HarnessWeb {
  me: WebMe
  /** POSTs /logout (clears the session cookie) and lands on /login. */
  logout(): void
  /** Calls `cb` when a notification tap (or `?attach=`) asks to open a session; requests made before any subscriber are replayed. Returns the unsubscribe. */
  onAttach(cb: (ref: { host: string; session: string }) => void): () => void
  /** True when this device has a push subscription, so the in-page notification is redundant. */
  pushActive(): boolean
}

declare global {
  interface Window {
    harnessWeb?: HarnessWeb
  }
}
