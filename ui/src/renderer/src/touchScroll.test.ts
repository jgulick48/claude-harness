import { describe, expect, it } from 'vitest'
import { MIN_VELOCITY, VelocityTracker, lockDirection, momentumStep, wheelDeltaForDrag } from './touchScroll'

describe('lockDirection', () => {
  it('stays pending below the threshold', () => {
    expect(lockDirection(3, 5)).toBe('pending')
  })
  it('locks vertical for a mostly vertical drag', () => {
    expect(lockDirection(2, 12)).toBe('vertical')
    expect(lockDirection(-5, -20)).toBe('vertical')
  })
  it('locks horizontal otherwise', () => {
    expect(lockDirection(20, 5)).toBe('horizontal')
    expect(lockDirection(12, 12)).toBe('horizontal')
  })
})

describe('wheelDeltaForDrag', () => {
  it('inverts so content follows the finger', () => {
    expect(wheelDeltaForDrag(10)).toBe(-10)
    expect(wheelDeltaForDrag(-4)).toBe(4)
  })
})

describe('VelocityTracker', () => {
  it('measures px/ms over recent samples', () => {
    const v = new VelocityTracker()
    v.add(1000, 0)
    v.add(1050, 25)
    v.add(1100, 50)
    expect(v.velocity(1100)).toBeCloseTo(0.5)
  })
  it('is zero when the finger rested before release', () => {
    const v = new VelocityTracker()
    v.add(1000, 0)
    v.add(1050, 50)
    expect(v.velocity(1500)).toBe(0)
  })
  it('is zero with a single sample and after reset', () => {
    const v = new VelocityTracker()
    v.add(1000, 0)
    expect(v.velocity(1000)).toBe(0)
    v.add(1010, 10)
    v.reset()
    expect(v.velocity(1010)).toBe(0)
  })
  it('ignores samples older than the window', () => {
    const v = new VelocityTracker()
    v.add(1000, 0)
    v.add(1010, 100)
    v.add(1180, 101)
    v.add(1200, 103)
    expect(v.velocity(1200)).toBeCloseTo(0.1)
  })
})

describe('momentumStep', () => {
  it('decays velocity and keeps the sign', () => {
    const a = momentumStep(-1, 16)
    expect(a.v).toBeLessThan(0)
    expect(Math.abs(a.v)).toBeLessThan(1)
    expect(a.delta).toBeLessThan(0)
    expect(a.done).toBe(false)
  })
  it('covers the same distance regardless of frame rate', () => {
    let v1 = 2
    let d1 = 0
    for (let i = 0; i < 20; i++) {
      const s = momentumStep(v1, 10)
      d1 += s.delta
      v1 = s.v
    }
    const s2 = momentumStep(2, 200)
    expect(d1).toBeCloseTo(s2.delta, 5)
  })
  it('finishes when slow', () => {
    expect(momentumStep(MIN_VELOCITY * 1.01, 1000).done).toBe(true)
    expect(momentumStep(0, 16).done).toBe(true)
  })
})
