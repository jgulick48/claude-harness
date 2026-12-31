/** Payload of the core's sessions.restored event. */
export interface RestoredEvent {
  host?: string
  restored?: { name?: string; label?: string }[]
  failed?: { label?: string; error?: string }[]
}

const plural = (n: number): string => `${n} session${n === 1 ? '' : 's'}`

/** Toast text for a sessions.restored event; null when there is nothing to say. */
export function restoreToastText(ev: RestoredEvent, hostName: string): string | null {
  const ok = ev.restored?.length ?? 0
  const failed = ev.failed ?? []
  if (ok === 0 && failed.length === 0) return null
  const names = failed.map((f) => f.label || 'a session')
  let failText = ''
  if (failed.length === 1) {
    failText = `couldn't restore ${names[0]}${failed[0].error ? `: ${failed[0].error}` : ''}`
  } else if (failed.length > 1) {
    failText = `couldn't restore ${failed.length}: ${names.join(', ')}`
  }
  if (ok === 0) {
    const head = `Couldn't restore ${plural(failed.length)} on ${hostName}`
    return failed.length === 1 && failed[0].error ? `${head}: ${failed[0].error}` : `${head}: ${names.join(', ')}`
  }
  const head = `Restored ${plural(ok)} on ${hostName}`
  return failText ? `${head} · ${failText}` : head
}
