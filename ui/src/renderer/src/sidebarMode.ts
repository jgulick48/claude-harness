// How the sidebar presents itself. On a narrow screen (a phone) it is always
// the collapsed rail; expanding it opens an overlay drawer that does not push
// the layout. The saved rail preference belongs to wide screens only.

export const NARROW_QUERY = '(max-width: 700px)'

export interface SidebarModeInput {
  narrow: boolean
  /** The saved desktop preference: collapsed to the rail. */
  pref: boolean
  drawerOpen: boolean
}

/** Whether the rail (rather than the full sidebar) is what shows. */
export function effectiveRail(i: SidebarModeInput): boolean {
  return i.narrow ? !i.drawerOpen : i.pref
}

/** Whether the full sidebar is an overlay drawer. */
export function isDrawer(i: SidebarModeInput): boolean {
  return i.narrow && i.drawerOpen
}

export type ToggleResult = { pref: boolean; drawerOpen: boolean; savePref: boolean }

/** Expand/collapse: narrow flips the drawer and never touches the saved pref. */
export function toggleSidebar(i: SidebarModeInput): ToggleResult {
  if (i.narrow) return { pref: i.pref, drawerOpen: !i.drawerOpen, savePref: false }
  return { pref: !i.pref, drawerOpen: false, savePref: true }
}
