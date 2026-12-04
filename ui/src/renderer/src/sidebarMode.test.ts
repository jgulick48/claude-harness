import { describe, expect, it } from 'vitest'
import { effectiveRail, isDrawer, toggleSidebar } from './sidebarMode'

describe('sidebarMode', () => {
  it('wide follows the saved pref', () => {
    expect(effectiveRail({ narrow: false, pref: false, drawerOpen: false })).toBe(false)
    expect(effectiveRail({ narrow: false, pref: true, drawerOpen: false })).toBe(true)
    expect(isDrawer({ narrow: false, pref: false, drawerOpen: true })).toBe(false)
  })
  it('narrow is the rail regardless of pref until the drawer opens', () => {
    expect(effectiveRail({ narrow: true, pref: false, drawerOpen: false })).toBe(true)
    expect(effectiveRail({ narrow: true, pref: true, drawerOpen: true })).toBe(false)
    expect(isDrawer({ narrow: true, pref: true, drawerOpen: true })).toBe(true)
  })
  it('toggling narrow leaves the pref alone', () => {
    expect(toggleSidebar({ narrow: true, pref: false, drawerOpen: false })).toEqual({ pref: false, drawerOpen: true, savePref: false })
    expect(toggleSidebar({ narrow: true, pref: true, drawerOpen: true })).toEqual({ pref: true, drawerOpen: false, savePref: false })
  })
  it('toggling wide flips and saves the pref', () => {
    expect(toggleSidebar({ narrow: false, pref: false, drawerOpen: false })).toEqual({ pref: true, drawerOpen: false, savePref: true })
  })
})
