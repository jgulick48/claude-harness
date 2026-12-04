import { describe, expect, it } from 'vitest'
import { COMPOSE_KEYS, enterSends, keySequence, submitPlan } from './composeKeys'

describe('keySequence', () => {
  it('maps the fixed keys', () => {
    expect(keySequence('esc', false)).toBe('\x1b')
    expect(keySequence('tab', false)).toBe('\t')
    expect(keySequence('shiftTab', false)).toBe('\x1b[Z')
    expect(keySequence('ctrlC', false)).toBe('\x03')
    expect(keySequence('enter', false)).toBe('\r')
  })
  it('maps arrows in normal mode', () => {
    expect(['up', 'down', 'left', 'right'].map((k) => keySequence(k as never, false))).toEqual([
      '\x1b[A',
      '\x1b[B',
      '\x1b[D',
      '\x1b[C'
    ])
  })
  it('uses SS3 arrows in application cursor mode, other keys unchanged', () => {
    expect(['up', 'down', 'left', 'right'].map((k) => keySequence(k as never, true))).toEqual([
      '\x1bOA',
      '\x1bOB',
      '\x1bOD',
      '\x1bOC'
    ])
    expect(keySequence('esc', true)).toBe('\x1b')
  })
  it('has a button for every key', () => {
    expect(COMPOSE_KEYS.map((k) => k.label)).toEqual(['Esc', 'Tab', '⇧Tab', '↑', '↓', '←', '→', '^C', 'Enter'])
  })
})

describe('submitPlan', () => {
  it('pastes then presses Enter for text', () => {
    expect(submitPlan('hello')).toEqual({ paste: 'hello', enterDelay: 50 })
  })
  it('keeps inner newlines, drops trailing ones', () => {
    expect(submitPlan('a\nb\n\n').paste).toBe('a\nb')
  })
  it('is just Enter when empty or blank', () => {
    expect(submitPlan('')).toEqual({ paste: null, enterDelay: 0 })
    expect(submitPlan('  \n ')).toEqual({ paste: null, enterDelay: 0 })
  })
})

describe('enterSends', () => {
  it('sends on plain Enter only', () => {
    expect(enterSends({ key: 'Enter', shiftKey: false })).toBe(true)
    expect(enterSends({ key: 'Enter', shiftKey: true })).toBe(false)
    expect(enterSends({ key: 'Enter', shiftKey: false, isComposing: true })).toBe(false)
    expect(enterSends({ key: 'a', shiftKey: false })).toBe(false)
  })
})
