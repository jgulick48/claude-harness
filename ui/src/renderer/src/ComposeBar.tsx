import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { Terminal } from '@xterm/xterm'
import { COMPOSE_KEYS, enterSends, keySequence, submitPlan, type ComposeKey } from './composeKeys'

const COARSE_QUERY = '(pointer: coarse)'

/** True while the primary pointer is coarse (a touch screen); follows changes live. */
export function useCoarsePointer(): boolean {
  const [coarse, setCoarse] = useState(() => window.matchMedia(COARSE_QUERY).matches)
  useEffect(() => {
    const mq = window.matchMedia(COARSE_QUERY)
    const on = (): void => setCoarse(mq.matches)
    on()
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [])
  return coarse
}

interface Props {
  /** The pane's current terminal; read at action time since it is recreated on reattach. */
  getTerm: () => Terminal | null
}

// Buttons must not take focus from the textarea, or the soft keyboard closes.
const keepFocus = (e: React.SyntheticEvent): void => e.preventDefault()

/** Mobile input: an autocorrecting textarea, Send, and a row of keys phone keyboards lack. */
export function ComposeBar({ getTerm }: Props): React.JSX.Element {
  const [text, setText] = useState('')
  const area = useRef<HTMLTextAreaElement>(null)
  const timers = useRef<Set<ReturnType<typeof setTimeout>>>(new Set())

  useEffect(() => {
    const t = timers.current
    return () => t.forEach(clearTimeout)
  }, [])

  // Auto-grow up to ~5 lines; the pane's ResizeObserver refits the terminal.
  useLayoutEffect(() => {
    const el = area.current
    if (!el) return
    el.style.height = 'auto'
    const cs = getComputedStyle(el)
    const line = parseFloat(cs.lineHeight) || 22
    const pad = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom)
    el.style.height = `${Math.min(el.scrollHeight, line * 5 + pad)}px`
  }, [text])

  const sendKey = useCallback(
    (key: ComposeKey) => {
      const term = getTerm()
      if (term) term.input(keySequence(key, term.modes.applicationCursorKeysMode), true)
    },
    [getTerm]
  )

  const send = useCallback(() => {
    const term = getTerm()
    if (!term) return
    const plan = submitPlan(text)
    if (plan.paste === null) {
      sendKey('enter')
    } else {
      term.paste(plan.paste)
      const t = setTimeout(() => {
        timers.current.delete(t)
        sendKey('enter')
      }, plan.enterDelay)
      timers.current.add(t)
    }
    setText('')
    // Keep the soft keyboard up.
    area.current?.focus()
  }, [getTerm, sendKey, text])

  return (
    <div className="compose-bar" data-testid="compose-bar">
      <div className="compose-row">
        <textarea
          ref={area}
          className="compose-input"
          data-testid="compose-input"
          rows={1}
          value={text}
          placeholder="Message"
          aria-label="Message to send to the terminal"
          autoCapitalize="sentences"
          autoCorrect="on"
          autoComplete="on"
          spellCheck
          enterKeyHint="send"
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (enterSends(e.nativeEvent)) {
              e.preventDefault()
              send()
            }
          }}
        />
        <button
          className="compose-send"
          data-testid="compose-send"
          onPointerDown={keepFocus}
          onMouseDown={keepFocus}
          onClick={send}
        >
          Send
        </button>
      </div>
      <div className="compose-keys" data-testid="compose-keys">
        {COMPOSE_KEYS.map((k) => (
          <button
            key={k.key}
            className="compose-key"
            title={k.title}
            aria-label={k.title}
            onPointerDown={keepFocus}
            onMouseDown={keepFocus}
            onClick={() => sendKey(k.key)}
          >
            {k.label}
          </button>
        ))}
      </div>
    </div>
  )
}
