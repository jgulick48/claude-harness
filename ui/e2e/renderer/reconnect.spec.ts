import type { Page } from '@playwright/test'
import { expect, runInTerminal, test, useEnv } from '../support/harness'

// A lost core connection (a phone app sent to the background) reconnects, and
// open terminals reattach on their own.
test.skip(process.platform === 'win32', 'needs tmux')

const env = useEnv({ homeDirs: ['proj'] })

declare global {
  interface Window {
    __sockets: WebSocket[]
  }
}

// Remembers every socket the page opens, so the test can cut the app's one.
function trackSockets(): void {
  const Native = window.WebSocket
  window.__sockets = []
  class Tracked extends Native {
    constructor(url: string | URL, protocols?: string | string[]) {
      super(url, protocols)
      window.__sockets.push(this)
    }
  }
  window.WebSocket = Tracked
}

async function createShell(page: Page, name: string): Promise<void> {
  const { url, token } = env().core.core.info
  await page.evaluate(
    async ({ url, token, dir, name }) => {
      const ws = new WebSocket(`${url}?token=${token}`)
      await new Promise((r) => (ws.onopen = r))
      await new Promise<void>((res) => {
        ws.onmessage = (ev) => {
          if (typeof ev.data !== 'string') return
          const m = JSON.parse(ev.data)
          if (m.id === 1 && (m.type === 'result' || m.type === 'error')) res()
        }
        ws.send(JSON.stringify({ type: 'sessions.create', host: 'local', dir, name, command: 'shell', id: 1 }))
      })
      ws.close()
    },
    { url, token, dir: env().core.home, name }
  )
}

test('an open terminal reattaches after the connection drops', async ({ page }) => {
  await page.addInitScript(trackSockets)
  await page.reload()
  await expect(page.getByText(/^Core:/)).toHaveText(/connected/)
  await createShell(page, 'recon')
  await page.getByRole('button', { name: /^recon(\s|$)/ }).click()
  await runInTerminal(page, 'echo before-$((2*3))', 'before-6')

  // Cut the app's socket: every one opened so far that is still open.
  await page.evaluate(() => window.__sockets.forEach((s) => s.readyState === WebSocket.OPEN && s.close()))

  await expect(page.getByText(/^Core:/)).toHaveText(/connected/, { timeout: 15_000 })
  await expect(page.locator('.xterm-rows')).toContainText('before-6')
  await expect(page.getByText(/Could not attach/)).toHaveCount(0)
  await runInTerminal(page, 'echo after-$((3*3))', 'after-9')
  expect(await page.evaluate(() => window.__sockets.length)).toBeGreaterThan(1)
})
