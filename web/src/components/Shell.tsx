import { Link, Outlet } from '@tanstack/react-router'
import { useMeta } from '../api/endpoints'
import { useBranding } from '../branding'
import { Icon } from './Icon'

const NAV = [
  { to: '/', icon: 'house', label: 'Home' },
  { to: '/recent', icon: 'clock', label: 'Recent' },
  { to: '/starred', icon: 'star', label: 'Starred' },
  { to: '/shares', icon: 'link', label: 'Shared links' },
  { to: '/trash', icon: 'trash-2', label: 'Trash' },
] as const

function NavItem({ to, icon, label }: { to: string; icon: string; label: string }) {
  return (
    // Targets other than "/" are placeholders until their phases.
    <Link
      to={to}
      className="nav-item"
      activeProps={{ className: 'nav-item is-active', 'aria-current': 'page' }}
      activeOptions={{ exact: true }}
    >
      <Icon name={icon} />
      <span className="label">{label}</span>
    </Link>
  )
}

export function InsecureBanner() {
  // TODO(Phase 4): show only to admins. For now, shown whenever the server reports insecure transport.
  const { data } = useMeta()
  if (!data?.insecure_transport) return null
  return (
    <div className="banner banner--bar banner--warning" role="note">
      <Icon name="triangle-alert" />
      <span>
        <b>Encryption is off.</b> Passwords and files travel unencrypted on this network. Switch to HTTPS in Settings,
        Protocols and transport.
      </span>
    </div>
  )
}

export function Shell() {
  const brand = useBranding()
  return (
    <div className="app">
      <aside className="sidebar" aria-label="Main">
        <div className="sidebar__brand">
          <img className="logo" src={brand.logoUrl} alt={brand.companyName} />
        </div>
        <div className="sidebar__actions">
          <button className="btn btn--new btn--primary" type="button" aria-haspopup="menu">
            <Icon name="plus" size="lg" />
            New
          </button>
        </div>
        <nav className="sidebar__nav" aria-label="Workspace">
          {NAV.map((n) => (
            <NavItem key={n.to} {...n} />
          ))}
          <div className="nav-label">Projects</div>
        </nav>
        <div className="sidebar__foot">
          <Link to="/connect" className="nav-item" style={{ margin: '0 calc(-1 * var(--space-2))' }}>
            <Icon name="hard-drive" />
            <span className="label">Connect a drive or FTP app</span>
          </Link>
        </div>
      </aside>
      <div className="main">
        <InsecureBanner />
        <header className="topbar" aria-label="Top bar">
          <label className="search">
            <Icon name="search" size="lg" />
            <input type="search" placeholder="Search all my projects" aria-label="Search files" />
          </label>
          <div className="topbar__spacer" />
          <button className="icon-btn" type="button" aria-label="Help">
            <Icon name="circle-help" size="lg" />
          </button>
          <button className="icon-btn" type="button" aria-label="Notifications">
            <Icon name="bell" size="lg" />
          </button>
          <button className="icon-btn" type="button" aria-label="Account" style={{ width: 'auto', padding: '0 4px' }}>
            <span className="avatar avatar--neutral">
              <Icon name="user" />
            </span>
          </button>
        </header>
        <div className="scroll">
          <Outlet />
        </div>
      </div>
    </div>
  )
}
