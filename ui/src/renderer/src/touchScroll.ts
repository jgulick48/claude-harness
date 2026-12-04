// Gesture math for one-finger touch scrolling of a terminal. Pure: the caller
// owns the DOM events and the clock (timestamps are passed in).

/** Finger travel (px) before the gesture direction is decided. */
export const LOCK_THRESHOLD = 8
/** A drag is vertical when |dy| exceeds |dx| by this factor ("mostly vertical"). */
export const VERTICAL_RATIO = 1.2
/** Only samples this recent (ms) count towards the release velocity. */
export const VELOCITY_WINDOW_MS = 100
/** Momentum velocity decay time constant (ms). */
export const MOMENTUM_TAU_MS = 325
/** Momentum stops below this speed (px/ms). */
export const MIN_VELOCITY = 0.02

export type Lock = 'pending' | 'vertical' | 'horizontal'

/** Decides the gesture direction from the total travel since touchstart. */
export function lockDirection(dx: number, dy: number, threshold = LOCK_THRESHOLD): Lock {
  const ax = Math.abs(dx)
  const ay = Math.abs(dy)
  if (ax < threshold && ay < threshold) return 'pending'
  return ay >= threshold && ay > ax * VERTICAL_RATIO ? 'vertical' : 'horizontal'
}

/** Wheel deltaY for a finger movement: inverted so content follows the finger. */
export function wheelDeltaForDrag(fingerDy: number): number {
  return -fingerDy
}

interface Sample {
  t: number
  y: number
}

/** Tracks finger y over time; velocity is px/ms of finger movement. */
export class VelocityTracker {
  private samples: Sample[] = []

  reset(): void {
    this.samples = []
  }

  add(t: number, y: number): void {
    this.samples.push({ t, y })
    // Keep a little more than the window so a slow final move still has a baseline.
    const cutoff = t - VELOCITY_WINDOW_MS * 2
    while (this.samples.length > 2 && this.samples[0].t < cutoff) this.samples.shift()
  }

  /**
   * Finger velocity at release time `now` (px/ms), over the last
   * VELOCITY_WINDOW_MS of movement (always at least the last two samples, so
   * slow event delivery still yields a velocity). 0 if the finger rested
   * before release.
   */
  velocity(now: number): number {
    const n = this.samples.length
    if (n < 2) return 0
    const last = this.samples[n - 1]
    if (now - last.t > VELOCITY_WINDOW_MS) return 0
    let i = n - 2
    while (i > 0 && last.t - this.samples[i - 1].t <= VELOCITY_WINDOW_MS) i--
    const first = this.samples[i]
    const dt = last.t - first.t
    return dt > 0 ? (last.y - first.y) / dt : 0
  }
}

export interface MomentumStep {
  /** Pixels to scroll this frame (same sign convention as the velocity). */
  delta: number
  /** Velocity after this frame. */
  v: number
  done: boolean
}

/** One animation frame of exponentially decaying momentum. */
export function momentumStep(v: number, dtMs: number): MomentumStep {
  const dt = Math.max(0, dtMs)
  const next = v * Math.exp(-dt / MOMENTUM_TAU_MS)
  // Integral of the decaying velocity over dt, so frame rate does not change distance.
  const delta = v * MOMENTUM_TAU_MS * (1 - Math.exp(-dt / MOMENTUM_TAU_MS))
  return { delta, v: next, done: Math.abs(next) < MIN_VELOCITY }
}
