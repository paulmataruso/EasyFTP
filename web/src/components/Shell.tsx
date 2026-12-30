// SPDX-License-Identifier: AGPL-3.0-only

import { BrandLogo } from './BrandLogo'
import { CatchBoundary, Link, Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { client, setCsrfToken } from '../api/client'
import { registerSessionExpiryHandler } from '../sessionExpiry'
import { uploads } from '../features/files/uploadStore'
import { claimConversions, resetConversions } from '../features/office/convertStore'
import { SidebarProjects } from '../features/files/SidebarProjects'
import { NewMenu } from '../features/files/NewMenu'
import { can, canTeam, isAdmin, isCompanySide, useSession, type Capability, type SessionInfo } from '../session'
import { getThemePref, setThemePref, type ThemePref } from '../theme'
import { RouteError } from '../routes/RouteError'
import { Icon } from './Icon'
import { NAV_OVERLAY_QUERY, PANES } from './panes'
import { ResizablePane } from './ResizablePane'
import { useMediaQuery } from './useMediaQuery'
import { isDesktopApp } from '../desktop/bridge'
import { isEditorPath } from '../features/office/EditorPage'
import { DesktopDialog, type DesktopDialogKind } from '../desktop/DesktopDialogs'
import { useInstaller } from '../desktop/installer'
import { Avatar, DropdownMenu, IconButton, type MenuEntry } from './ui'

interface NavDef {
  to: string
  icon: string
  label: string
  /** Match only the exact path (for "/" and section roots). */
  exact?: boolean
}

function NavItem({ to, icon, label, exact }: NavDef) {
  return (
    <Link
      to={to}
      className="nav-item"
      activeProps={{ className: 'nav-item is-active', 'aria-current': 'page' }}
      activeOptions={{ exact: exact ?? false }}
    >
      <Icon name={icon} />
      <span className="label">{label}</span>
    </Link>
  )
}

function NavGroup({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <div className="nav-label">{label}</div>
      {children}
    </>
  )
}

/** Information architecture §2: the sidebar shows only what the signed-in user may use. */
export function workspaceNav(s: SessionInfo): NavDef[] {
  const items: NavDef[] = [
    { to: '/', icon: 'house', label: 'Home', exact: true },
    { to: '/recent', icon: 'clock', label: 'Recent' },
    { to: '/starred', icon: 'star', label: 'Starred' },
  ]
  if (isCompanySide(s) || s.features.sharing_enabled) items.push({ to: '/shares', icon: 'link', label: 'Shared links' })
  items.push({ to: '/trash', icon: 'trash-2', label: 'Trash' })
  return items
}

export function clientNav(s: SessionInfo): NavDef[] {
  if (s.user.kind !== 'client') return []
  const items: NavDef[] = []
  if (canTeam(s, 'team.manage') || canTeam(s, 'team.invite') || canTeam(s, 'team.access'))
    items.push({ to: '/team', icon: 'users', label: 'Team' })
  items.push({ to: '/activity', icon: 'activity', label: 'Activity' })
  return items
}

const ADMIN_ITEMS: (NavDef & { need?: Capability[] })[] = [
  { to: '/admin', icon: 'layout-dashboard', label: 'Dashboard', exact: true },
  { to: '/admin/clients', icon: 'building-2', label: 'Clients', need: ['clients.view', 'clients.manage'] },
  { to: '/admin/projects', icon: 'folder-kanban', label: 'Projects', need: ['projects.view_all', 'projects.manage'] },
  { to: '/admin/people', icon: 'users', label: 'People', need: ['users.manage', 'staff.manage'] },
  { to: '/admin/shares', icon: 'link', label: 'Shared links', need: ['shares.manage_all'] },
  { to: '/admin/audit', icon: 'scroll-text', label: 'Audit log', need: ['audit.view'] },
  { to: '/admin/settings', icon: 'settings', label: 'Settings', need: ['settings.manage', 'protocols.manage', 'security.manage'] },
  { to: '/admin/branding', icon: 'palette', label: 'Branding', need: ['branding.manage'] },
]

export function adminNav(s: SessionInfo): NavDef[] {
  if (!isCompanySide(s)) return []
  const items = ADMIN_ITEMS.filter((i) => !i.need || i.need.some((c) => can(s, c)))
  // The dashboard is useful only alongside at least one other admin page.
  return items.length > 1 ? items : []
}

export function InsecureBanner() {
  const s = useSession()
  // Only the portal admin can act on it; everyone else sees the login-page notice instead.
  if (!s.features.insecure_transport || !isAdmin(s)) return null
  return (
    <div className="banner banner--bar banner--warning" role="note">
      <Icon name="triangle-alert" />
      <span>
        <b>Encryption is off.</b> Passwords and files travel unencrypted on this network.{' '}
        <Link to="/admin/settings">Switch to HTTPS in Settings, Protocols and transport.</Link>
      </span>
    </div>
  )
}

/** A page that throws while rendering is replaced by an error panel; the sidebar and top bar stay. */
function PageBoundary() {
  // Keyed on the rendered page (not the URL, which changes before the new page replaces the broken one).
  const page = useRouterState({ select: (st) => st.matches[st.matches.length - 1]?.id })
  return (
    <CatchBoundary getResetKey={() => page} errorComponent={RouteError}>
      <Outlet />
    </CatchBoundary>
  )
}

/** Drops everything that belongs to the signed-in user and goes to /login. */
function useEndSession() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  return useCallback(async () => {
    setCsrfToken(null)
    uploads.clear()
    resetConversions()
    // Leave the shell before dropping the cached session, or its components render without one and throw.
    await navigate({ to: '/login' })
    qc.clear()
  }, [navigate, qc])
}

function AccountMenu({ s }: { s: SessionInfo }) {
  const navigate = useNavigate()
  const [desktopDialog, setDesktopDialog] = useState<DesktopDialogKind | null>(null)
  const installer = useInstaller()
  const inApp = isDesktopApp()
  const theme = getThemePref()
  const themeItem = (pref: ThemePref, label: string): MenuEntry => ({
    id: `theme-${pref}`,
    label,
    icon: theme === pref ? 'check' : undefined,
    onSelect: () => setThemePref(pref),
  })
  const endSession = useEndSession()
  const signOut = async () => {
    try {
      await client.POST('/auth/logout')
    } finally {
      await endSession()
    }
  }
  const items: MenuEntry[] = [
    { type: 'label', label: s.user.display_name },
    { id: 'profile', label: 'Profile and password', icon: 'user', onSelect: () => void navigate({ to: '/account' }) },
  ]
  if (s.features.protocols_available.length > 0)
    items.push({ id: 'connect', label: 'Connect a drive or FTP app', icon: 'hard-drive', onSelect: () => void navigate({ to: '/account/connect' }) })
  if (installer && !inApp)
    items.push({ id: 'get-windows-app', label: 'Get the Windows app', icon: 'monitor', onSelect: () => void navigate({ to: '/account/connect' }) })
  if (inApp)
    items.push(
      { type: 'separator' },
      { id: 'desktop-edits', label: 'Files open for editing', icon: 'external-link', onSelect: () => setDesktopDialog('edits') },
      { id: 'desktop-folder', label: 'Download folder…', icon: 'folder-open', onSelect: () => setDesktopDialog('folder') },
      { id: 'desktop-portal', label: 'Change portal', icon: 'refresh-cw', onSelect: () => setDesktopDialog('portal') },
      { id: 'desktop-about', label: 'About this app', icon: 'monitor', onSelect: () => setDesktopDialog('about') },
    )
  items.push(
    { type: 'separator' },
    { type: 'label', label: 'Theme' },
    themeItem('light', 'Light'),
    themeItem('dark', 'Dark'),
    themeItem('system', 'System'),
    { type: 'separator' },
    { id: 'about', label: 'About', icon: 'info', onSelect: () => void navigate({ to: '/about' }) },
    { id: 'signout', label: 'Sign out', icon: 'log-out', onSelect: () => void signOut() },
  )
  return (
    <>
    <DropdownMenu
      label="Account"
      align="end"
      items={items}
      trigger={(p) => (
        <button {...p} className="icon-btn" type="button" aria-label="Account" style={{ width: 'auto', padding: '0 4px' }}>
          <Avatar name={s.user.display_name} size="sm" cssInitials />
        </button>
      )}
    />
    {inApp && desktopDialog && <DesktopDialog kind={desktopDialog} onClose={() => setDesktopDialog(null)} />}
    </>
  )
}

/** Top-bar search: Enter opens the results page; the box keeps the query while you are on it. */
function SearchBox() {
  const navigate = useNavigate()
  const onSearchPage = useRouterState({ select: (st) => st.location.pathname === '/search' })
  const urlQuery = useRouterState({ select: (st) => (st.location.pathname === '/search' ? String((st.location.search as { q?: string }).q ?? '') : '') })
  const [value, setValue] = useState(urlQuery)
  // Follow the address bar (back/forward, a new search) without an effect.
  const [seen, setSeen] = useState(urlQuery)
  if (seen !== urlQuery) {
    setSeen(urlQuery)
    if (onSearchPage) setValue(urlQuery)
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const q = value.trim()
    if (q) void navigate({ to: '/search', search: { q } })
  }
  return (
    <form className="search" role="search" onSubmit={submit}>
      <Icon name="search" size="lg" />
      <input type="search" placeholder="Search all my projects" aria-label="Search files" value={value} onChange={(e) => setValue(e.target.value)} />
    </form>
  )
}

export function Shell() {
  const s = useSession()
  const endSession = useEndSession()
  // Covers a change of account that did not go through sign-out.
  useEffect(() => claimConversions(s.user.id), [s.user.id])
  const editor = useRouterState({ select: (st) => isEditorPath(st.location.pathname) })
  // A data request answered "unauthenticated" means the session expired: back to sign-in with a clean slate.
  useEffect(() => {
    let done = false
    return registerSessionExpiryHandler(() => {
      if (done) return
      done = true
      void endSession()
    })
  }, [endSession])
  // In a narrow window the navigation is hidden until asked for, and closes again on navigating.
  const narrow = useMediaQuery(NAV_OVERLAY_QUERY)
  const pathname = useRouterState({ select: (st) => st.location.pathname })
  const [navOpenAt, setNavOpenAt] = useState<string | null>(null)
  if (navOpenAt !== null && (navOpenAt !== pathname || !narrow)) setNavOpenAt(null)
  const navOpen = narrow && navOpenAt === pathname
  const navRef = useRef<HTMLElement>(null)
  const navToggle = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (navOpen) navRef.current?.querySelector<HTMLElement>('nav a')?.focus()
  }, [navOpen])
  const closeNav = () => {
    setNavOpenAt(null)
    navToggle.current?.querySelector('button')?.focus()
  }
  const team = clientNav(s)
  const admin = adminNav(s)
  // Until the password is changed the API refuses everything else, so show a bare frame instead of a nav full of failing queries.
  if (s.user.must_change_password) {
    return (
      <div className="app app--bare">
        <div className="main">
          <header className="topbar" aria-label="Top bar">
            <BrandLogo header />
            <div className="topbar__spacer" />
            <AccountMenu s={s} />
          </header>
          <div className="scroll">
            <PageBoundary />
          </div>
        </div>
      </div>
    )
  }
  // The editor takes the whole window: no sidebar or top bar behind it to tab into.
  if (editor) return <PageBoundary />
  return (
    <div className="app">
      {navOpen && <div className="nav-scrim" aria-hidden="true" onClick={closeNav} />}
      <ResizablePane
        {...PANES.nav}
        id="main-nav"
        className={navOpen ? 'is-open' : undefined}
        onClick={(e) => {
          // Also covers a link to the page already shown, which changes no address.
          if ((e.target as HTMLElement).closest('a')) setNavOpenAt(null)
        }}
        onKeyDown={(e) => {
          if (navOpen && e.key === 'Escape' && !(e.target as HTMLElement).closest('dialog, [role="menu"]')) closeNav()
        }}
      >
      <aside className="sidebar" aria-label="Main" ref={navRef}>
        <div className="sidebar__brand">
          <BrandLogo header />
        </div>
        <div className="sidebar__actions">
          <NewMenu />
        </div>
        <nav className="sidebar__nav" aria-label="Workspace">
          {workspaceNav(s).map((n) => (
            <NavItem key={n.to} {...n} />
          ))}
          <SidebarProjects />
          {team.length > 0 && (
            <NavGroup label={s.user.client?.name ?? 'Your company'}>
              {team.map((n) => (
                <NavItem key={n.to} {...n} />
              ))}
            </NavGroup>
          )}
          {admin.length > 0 && (
            <NavGroup label="Administration">
              {admin.map((n) => (
                <NavItem key={n.to} {...n} />
              ))}
            </NavGroup>
          )}
        </nav>
        {s.features.protocols_available.length > 0 && (
          <div className="sidebar__foot">
            <Link to="/account/connect" className="nav-item" style={{ margin: '0 calc(-1 * var(--space-2))' }}>
              <Icon name="hard-drive" />
              <span className="label">Connect a drive or FTP app</span>
            </Link>
          </div>
        )}
      </aside>
      </ResizablePane>
      <div className="main pane-center">
        <InsecureBanner />
        <header className="topbar" aria-label="Top bar">
          {narrow && (
            <div ref={navToggle}>
              <IconButton icon="list" aria-label="Navigation menu" aria-controls="main-nav" aria-expanded={navOpen} onClick={() => setNavOpenAt(navOpen ? null : pathname)} />
            </div>
          )}
          <SearchBox />
          <div className="topbar__spacer" />
          <Link to="/about" className="icon-btn" aria-label="Help">
            <Icon name="circle-help" size="lg" />
          </Link>
          <AccountMenu s={s} />
        </header>
        <div className="scroll">
          <PageBoundary />
        </div>
      </div>
    </div>
  )
}
