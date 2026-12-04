// Pure helpers for the mobile compose bar.

export type ComposeKey = 'esc' | 'tab' | 'shiftTab' | 'up' | 'down' | 'left' | 'right' | 'ctrlC' | 'enter'

export const COMPOSE_KEYS: ReadonlyArray<{ key: ComposeKey; label: string; title: string }> = [
  { key: 'esc', label: 'Esc', title: 'Escape' },
  { key: 'tab', label: 'Tab', title: 'Tab' },
  { key: 'shiftTab', label: '⇧Tab', title: 'Shift+Tab' },
  { key: 'up', label: '↑', title: 'Up' },
  { key: 'down', label: '↓', title: 'Down' },
  { key: 'left', label: '←', title: 'Left' },
  { key: 'right', label: '→', title: 'Right' },
  { key: 'ctrlC', label: '^C', title: 'Ctrl+C (interrupt)' },
  { key: 'enter', label: 'Enter', title: 'Enter' }
]

const ARROW: Partial<Record<ComposeKey, string>> = { up: 'A', down: 'B', right: 'C', left: 'D' }

/** The bytes a key-row button sends. Arrows use SS3 in application cursor mode. */
export function keySequence(key: ComposeKey, appCursor: boolean): string {
  const arrow = ARROW[key]
  if (arrow) return (appCursor ? '\x1bO' : '\x1b[') + arrow
  switch (key) {
    case 'esc':
      return '\x1b'
    case 'tab':
      return '\t'
    case 'shiftTab':
      return '\x1b[Z'
    case 'ctrlC':
      return '\x03'
    default:
      return '\r'
  }
}

/** Delay between a pasted message and its Enter, so the app sees them separately. */
export const ENTER_DELAY_MS = 50

export interface SubmitPlan {
  /** Text to paste (via term.paste), or null when there is nothing to paste. */
  paste: string | null
  /** Milliseconds to wait between the paste and Enter (0 with no paste). */
  enterDelay: number
}

/** What Send does: paste non-empty text then Enter; empty (or blank) text is just Enter. */
export function submitPlan(text: string): SubmitPlan {
  const body = text.replace(/[\r\n]+$/, '')
  if (body.trim() === '') return { paste: null, enterDelay: 0 }
  return { paste: body, enterDelay: ENTER_DELAY_MS }
}

export interface EnterKeyLike {
  key: string
  shiftKey: boolean
  isComposing?: boolean
}

/** Enter in the textarea sends; Shift+Enter inserts a newline; IME confirmation is left alone. */
export function enterSends(e: EnterKeyLike): boolean {
  return e.key === 'Enter' && !e.shiftKey && !e.isComposing
}
