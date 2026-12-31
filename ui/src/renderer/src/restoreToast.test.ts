import { describe, expect, it } from 'vitest'
import { restoreToastText } from './restoreToast'

describe('restoreToastText', () => {
  it('pluralises', () => {
    expect(restoreToastText({ restored: [{ label: 'a' }] }, 'devbox')).toBe('Restored 1 session on devbox')
    expect(restoreToastText({ restored: [{}, {}, {}] }, 'devbox')).toBe('Restored 3 sessions on devbox')
  })
  it('appends a single failure with its error', () => {
    expect(
      restoreToastText(
        {
          restored: [{}, {}],
          failed: [{ label: 'web', error: 'directory not found: /srv/web' }]
        },
        'devbox'
      )
    ).toBe("Restored 2 sessions on devbox · couldn't restore web: directory not found: /srv/web")
  })
  it('keeps several failures short', () => {
    expect(
      restoreToastText(
        {
          restored: [{}],
          failed: [
            { label: 'web', error: 'x' },
            { label: 'api', error: 'y' }
          ]
        },
        'd'
      )
    ).toBe("Restored 1 session on d · couldn't restore 2: web, api")
  })
  it('handles only failures', () => {
    expect(restoreToastText({ failed: [{ label: 'web', error: 'gone' }] }, 'd')).toBe(
      "Couldn't restore 1 session on d: gone"
    )
    expect(restoreToastText({ failed: [{ label: 'web' }, { label: 'api' }] }, 'd')).toBe(
      "Couldn't restore 2 sessions on d: web, api"
    )
  })
  it('returns null for empty events', () => {
    expect(restoreToastText({}, 'd')).toBeNull()
    expect(restoreToastText({ restored: [], failed: [] }, 'd')).toBeNull()
  })
})
