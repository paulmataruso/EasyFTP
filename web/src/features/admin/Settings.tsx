// SPDX-License-Identifier: AGPL-3.0-only

import { useRef, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams } from '@tanstack/react-router'
import { ApiError, client, unwrap } from '../../api/client'
import type { components } from '../../api/schema'
import { Icon } from '../../components/Icon'
import { Badge, Banner, Button, ConfirmDialog, CopyField, FieldError, FormRow, RadioCard, Skeleton, Switch, useToast } from '../../components/ui'
import { NotFoundPage } from '../../routes/NotFound'
import { can, sessionQuery, useSession, type Capability, type SessionInfo } from '../../session'
import { IpRules } from './IpRules'
import { AdminPage, FormError, errorMessage, fieldErrors, formatDate, useReauth } from './lib'

type Section = components['schemas']['SettingsSection']
// Nav ids include a few screens that are not settings-document sections.
type NavId = Section | 'demo'
type Doc = Record<string, unknown> & { section: Section; version: number }

interface SectionDef {
  id: NavId
  label: string
  cap: Capability
  nav: string
}
const SECTIONS: SectionDef[] = [
  { id: 'protocols', label: 'Protocols and transport', cap: 'protocols.manage', nav: 'protocols' },
  { id: 'security', label: 'Security and sessions', cap: 'security.manage', nav: 'security' },
  { id: 'sharing', label: 'Sharing', cap: 'settings.manage', nav: 'sharing' },
  { id: 'antivirus', label: 'Virus scanning', cap: 'settings.manage', nav: 'antivirus' },
  { id: 'email', label: 'Email', cap: 'settings.manage', nav: 'email' },
  { id: 'upload', label: 'Uploads', cap: 'settings.manage', nav: 'upload' },
  { id: 'storage', label: 'Storage', cap: 'settings.manage', nav: 'storage' },
  { id: 'retention', label: 'Retention', cap: 'settings.manage', nav: 'retention' },
  { id: 'audit', label: 'Audit settings', cap: 'audit.settings', nav: 'audit' },
  { id: 'backup', label: 'Backups', cap: 'settings.manage', nav: 'backup' },
  { id: 'demo', label: 'Demo data', cap: 'projects.manage', nav: 'demo' },
]

const FEATURE_SECTIONS = new Set<Section>(['sharing', 'protocols', 'transport'])

/** The first settings section this user may open, so the Settings nav item never lands on Not Found. */
export function firstSettingsSection(s: SessionInfo): Section {
  // Land on a real settings-document section, never the demo-data maintenance screen.
  return ((SECTIONS.find((x) => x.id !== 'demo' && can(s, x.cap)) ?? SECTIONS[0]!).id as Section)
}

function getIn(o: unknown, path: string[]): unknown {
  return path.reduce<unknown>((a, k) => (a && typeof a === 'object' ? (a as Record<string, unknown>)[k] : undefined), o)
}
function setIn<T>(o: T, path: string[], v: unknown): T {
  const [k, ...rest] = path
  const base = (o ?? {}) as Record<string, unknown>
  return { ...base, [k!]: rest.length ? setIn(base[k!], rest, v) : v } as T
}

/** Loads one settings section into a local draft and saves it with the version that was read. */
function useSection(section: Section) {
  const qc = useQueryClient()
  const toast = useToast()
  const reauth = useReauth()
  const key = ['admin', 'settings', section]
  const q = useQuery({ queryKey: key, queryFn: async () => unwrap(await client.GET('/admin/settings/{section}', { params: { path: { section } } })) as unknown as Doc })
  const [draft, setDraft] = useState<Doc | null>(null)
  const [conflict, setConflict] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const [saving, setSaving] = useState(false)
  // Number inputs the person emptied. They are kept out of the draft's numbers so an empty box never becomes 0 silently.
  const [blank, setBlank] = useState<string[]>([])
  const [localErrors, setLocalErrors] = useState<Record<string, string>>({})
  // Paths of the rows on screen, so errors that match no row can still be shown in the banner.
  const rows = useRef(new Set<string>())
  const value = draft ?? q.data
  return {
    section,
    query: q,
    value,
    dirty: draft !== null,
    conflict,
    error,
    saving,
    rows,
    fieldErrs: { ...fieldErrors(error), ...localErrors } as Record<string, string>,
    markBlank: (path: string[], isBlank: boolean) => {
      const k = path.join('.')
      setBlank((b) => (isBlank ? (b.includes(k) ? b : [...b, k]) : b.filter((x) => x !== k)))
      setLocalErrors((e) => {
        if (isBlank || !(k in e)) return e
        const rest = { ...e }
        delete rest[k]
        return rest
      })
    },
    get: (path: string[]) => getIn(value, path),
    set: (path: string[], v: unknown) => {
      if (value) setDraft(setIn(value, path, v))
    },
    discard: () => {
      setDraft(null)
      setError(null)
      setBlank([])
      setLocalErrors({})
    },
    reload: async () => {
      setDraft(null)
      setConflict(false)
      setError(null)
      setBlank([])
      setLocalErrors({})
      await q.refetch()
    },
    save: async (): Promise<boolean> => {
      if (!draft) return true
      if (blank.length > 0) {
        setLocalErrors(Object.fromEntries(blank.map((k) => [k, 'Enter a number.'])))
        return false
      }
      setSaving(true)
      setError(null)
      try {
        const saved = await reauth(async () =>
          unwrap(await client.PUT('/admin/settings/{section}', { params: { path: { section } }, body: draft as unknown as components['schemas']['SettingsDocument'] })),
        )
        qc.setQueryData(key, saved)
        // These sections feed session.features (sharing menu, protocol list, insecure-transport banner).
        if (FEATURE_SECTIONS.has(section)) void qc.invalidateQueries({ queryKey: sessionQuery.queryKey })
        setDraft(null)
        setBlank([])
        setLocalErrors({})
        return true
      } catch (e) {
        if (e instanceof ApiError && e.code === 'version_conflict') setConflict(true)
        else setError(e)
        return false
      } finally {
        setSaving(false)
      }
    },
    toast,
  }
}
type Handle = ReturnType<typeof useSection>

function Savebar({ handles }: { handles: Handle[] }) {
  const toast = useToast()
  const dirty = handles.filter((h) => h.dirty)
  const saving = handles.some((h) => h.saving)
  if (dirty.length === 0) return null
  async function saveAll() {
    for (const h of dirty) if (!(await h.save())) return
    toast.show({ message: 'Settings saved.' })
  }
  return (
    <div className="savebar">
      <span className="savebar__text">
        <Icon name="scroll-text" />
        Changes are recorded in the audit log
      </span>
      <Button disabled={saving} onClick={() => dirty.forEach((h) => h.discard())}>Cancel</Button>
      <Button variant="primary" disabled={saving} onClick={() => void saveAll()}>
        {saving ? 'Saving' : 'Save changes'}
      </Button>
    </div>
  )
}

const matchesRow = (rows: Set<string>, field: string) => {
  for (const r of rows) if (field === r || field.startsWith(r + '[')) return true
  return false
}

function Notices({ handles }: { handles: Handle[] }) {
  const conflict = handles.find((h) => h.conflict)
  const err = handles.find((h) => h.error)
  const blanks = handles.find((h) => Object.keys(h.fieldErrs).length > 0 && !h.error)
  // Errors tied to a row show under that row. Anything else (or a non-validation failure) goes in the banner.
  const loose = err ? Object.entries(err.fieldErrs).filter(([f]) => !matchesRow(err.rows.current, f)) : []
  const hasFields = !!err && Object.keys(err.fieldErrs).length > 0
  return (
    <>
      {conflict && (
        <Banner tone="warning" actions={<Button size="sm" onClick={() => void Promise.all(handles.map((h) => h.reload()))}>Reload</Button>}>
          <b>These settings changed while you were editing.</b> Reload to see the latest version. Your edits will be discarded.
        </Banner>
      )}
      {err && !hasFields && <FormError error={err.error} />}
      {err && hasFields && (
        <Banner tone="danger">
          <b>These settings were not saved.</b> Fix the rows marked below and save again.
          {loose.map(([f, m]) => (
            <div key={f}>{m}</div>
          ))}
        </Banner>
      )}
      {blanks && <Banner tone="danger"><b>These settings were not saved.</b> Fix the rows marked below and save again.</Banner>}
    </>
  )
}

function Loading() {
  return (
    <div aria-busy="true" aria-label="Loading settings">
      {[0, 1, 2, 3].map((i) => (
        <div key={i} style={{ padding: 'var(--space-3) 0' }}>
          <Skeleton width="100%" height={36} />
        </div>
      ))}
    </div>
  )
}

function Gatekeeper({ handles, children }: { handles: Handle[]; children: ReactNode }) {
  const failed = handles.find((h) => h.query.isError)
  if (failed)
    return (
      <Banner tone="danger" actions={<Button size="sm" onClick={() => handles.forEach((h) => void h.query.refetch())}>Try again</Button>}>
        {errorMessage(failed.query.error)}
      </Banner>
    )
  if (handles.some((h) => !h.value)) return <Loading />
  return (
    <>
      <Notices handles={handles} />
      {children}
      <Savebar handles={handles} />
    </>
  )
}

// ---- generic fields -------------------------------------------------------------------------

interface Field {
  path: string[]
  /** Server limits, used for the number input's min/max. */
  min?: number
  max?: number
  label: string
  help?: string
  kind: 'switch' | 'number' | 'size' | 'text' | 'select' | 'list' | 'secret'
  options?: [string, string][]
  nullable?: boolean
}

const SIZE_UNITS = [
  { id: 'MB', bytes: 1_000_000 },
  { id: 'GB', bytes: 1_000_000_000 },
] as const

/** A size in bytes entered as a number of MB or GB (the units used everywhere else in the portal). */
function SizeControl({ id, label, value, invalid, nullable, onChange }: { id: string; label: string; value: unknown; invalid: boolean; nullable?: boolean; onChange: (bytes: number | null, blank: boolean) => void }) {
  const bytes = typeof value === 'number' ? value : null
  const [unit, setUnit] = useState<(typeof SIZE_UNITS)[number]['id']>(bytes != null && bytes >= 1_000_000_000 && bytes % 1_000_000_000 === 0 ? 'GB' : 'MB')
  const per = SIZE_UNITS.find((u) => u.id === unit)!.bytes
  const [text, setText] = useState(bytes == null ? '' : String(bytes / per))
  // Follow the saved value when it changes from outside (after a reload or a save).
  const shown = text === '' ? null : Math.round(Number(text) * per)
  if (bytes !== shown && !(bytes == null && shown == null)) {
    setText(bytes == null ? '' : String(bytes / per))
  }
  const emit = (t: string, u: number) => {
    const empty = t === ''
    onChange(empty ? null : Math.round(Number(t) * u), empty && !nullable)
  }
  return (
    <div style={{ display: 'flex', gap: 'var(--space-2)' }}>
      <input
        id={id}
        className="input input--sm"
        style={{ width: 120, textAlign: 'right' }}
        type="number"
        min={0}
        step="any"
        aria-label={label}
        aria-invalid={invalid ? true : undefined}
        value={text}
        onChange={(e) => {
          setText(e.target.value)
          emit(e.target.value, per)
        }}
      />
      <select
        className="select select--sm"
        aria-label={`${label} unit`}
        value={unit}
        onChange={(e) => {
          const u = SIZE_UNITS.find((x) => x.id === e.target.value)!
          setUnit(u.id)
          emit(text, u.bytes)
        }}
      >
        {SIZE_UNITS.map((u) => (
          <option key={u.id} value={u.id}>
            {u.id}
          </option>
        ))}
      </select>
    </div>
  )
}

function FieldRow({ h, f }: { h: Handle; f: Field }) {
  const id = `${h.section}-${f.path.join('-')}`
  const v = h.get(f.path)
  const key = f.path.join('.')
  h.rows.current.add(key)
  const error = h.fieldErrs[key] ?? Object.entries(h.fieldErrs).find(([k]) => k.startsWith(key + '['))?.[1]
  let control: ReactNode
  switch (f.kind) {
    case 'switch':
      control = <Switch id={id} aria-label={f.label} checked={v === true} onChange={(e) => h.set(f.path, e.target.checked)} />
      break
    case 'number':
      control = (
        <input
          id={id}
          className="input input--sm"
          style={{ width: 120, textAlign: 'right' }}
          type="number"
          min={f.min ?? 0}
          max={f.max}
          aria-invalid={error ? true : undefined}
          value={typeof v === 'number' ? v : ''}
          onChange={(e) => {
            const empty = e.target.value === ''
            h.markBlank(f.path, empty && !f.nullable)
            h.set(f.path, empty ? null : Number(e.target.value))
          }}
        />
      )
      break
    case 'size':
      control = (
        <SizeControl
          id={id}
          label={f.label}
          value={v}
          invalid={!!error}
          nullable={f.nullable}
          onChange={(bytes, blank) => {
            h.markBlank(f.path, blank)
            h.set(f.path, bytes)
          }}
        />
      )
      break
    case 'select':
      control = (
        <select id={id} className="select select--sm" value={String(v ?? '')} onChange={(e) => h.set(f.path, e.target.value)}>
          {f.options!.map(([val, label]) => (
            <option key={val} value={val}>{label}</option>
          ))}
        </select>
      )
      break
    case 'list':
      control = (
        <input
          id={id}
          className="input input--sm"
          style={{ width: 280 }}
          placeholder="exe, bat, js"
          value={Array.isArray(v) ? v.join(', ') : ''}
          onChange={(e) => h.set(f.path, e.target.value.split(',').map((x) => x.trim()).filter(Boolean))}
        />
      )
      break
    case 'secret':
      control = (
        <input id={id} className="input input--sm" style={{ width: 280 }} type="password" autoComplete="new-password" placeholder={h.get(['smtp_password_set']) === true ? 'Password is set' : 'Not set'} value={typeof v === 'string' ? v : ''} onChange={(e) => h.set(f.path, e.target.value)} />
      )
      break
    default:
      control = <input id={id} className="input input--sm" style={{ width: 280 }} value={typeof v === 'string' ? v : ''} onChange={(e) => h.set(f.path, e.target.value)} />
  }
  return (
    <FormRow label={f.label} help={f.help} htmlFor={id} wide={f.kind !== 'switch'} error={error}>
      {control}
    </FormRow>
  )
}

function SectionBlock({ title, intro, h, fields, extra }: { title: string; intro?: string; h: Handle; fields: Field[]; extra?: ReactNode }) {
  const id = `${h.section}-h`
  return (
    <section className="settings-section" aria-labelledby={id}>
      <h2 id={id}>{title}</h2>
      {intro && <p>{intro}</p>}
      <div style={{ borderTop: '1px solid var(--border)' }}>
        {fields.map((f) => (
          <FieldRow key={f.path.join('.')} h={h} f={f} />
        ))}
      </div>
      {extra}
    </section>
  )
}

// Limits match the server's validators in internal/httpapi/h_settings_sections.go.
const num = (path: string[], label: string, help: string | undefined, min: number, max?: number, nullable?: boolean): Field => ({
  path,
  label,
  help: [help, max === undefined ? `At least ${min.toLocaleString()}.` : `Between ${min.toLocaleString()} and ${max.toLocaleString()}.`].filter(Boolean).join(' '),
  kind: 'number',
  nullable,
  min,
  max,
})
const size = (path: string[], label: string, help: string | undefined, nullable?: boolean): Field => ({ path, label, help, kind: 'size', nullable })
const sw = (path: string[], label: string, help?: string): Field => ({ path, label, help, kind: 'switch' })

// ---- screens ---------------------------------------------------------------------------------

function SimpleScreen({ section, title, intro, fields, extra }: { section: Section; title: string; intro?: string; fields: Field[]; extra?: (h: Handle) => ReactNode }) {
  const h = useSection(section)
  return (
    <Gatekeeper handles={[h]}>
      <SectionBlock title={title} intro={intro} h={h} fields={fields} extra={extra?.(h)} />
    </Gatekeeper>
  )
}

function SecurityScreen() {
  const sec = useSection('security')
  const ses = useSection('session')
  return (
    <Gatekeeper handles={[sec, ses]}>
      <SectionBlock
        title="Passwords and sign-in"
        intro="Rules for passwords and for pausing sign-in after failed attempts."
        h={sec}
        fields={[
          num(['password_min_length'], 'Minimum password length', 'Characters. The 10,000 most common passwords are always refused.', 12, 128),
          num(['lockout', 'threshold'], 'Failed attempts before sign-in pauses', undefined, 1, 100),
          num(['lockout', 'window_minutes'], 'Count failed attempts over', 'Minutes.', 1, 1440),
          num(['lockout', 'duration_minutes'], 'Pause sign-in for', 'Minutes.', 1, 1440),
          sw(['notify_on_new_ip_login'], 'Email people when they sign in from a new address'),
          sw(['admin_area_ip_allowlist_enabled'], 'Limit the admin area to allowed addresses'),
          sw(['protocol_ip_allowlist_enabled'], 'Limit file transfer apps to allowed addresses'),
        ]}
        extra={<IpRules />}
      />
      <SectionBlock
        title="Session lifetimes"
        intro="How long people stay signed in."
        h={ses}
        fields={[
          num(['admin_idle_minutes'], 'Company staff, idle timeout', 'Minutes without activity.', 5, 1440),
          num(['admin_absolute_hours'], 'Company staff, maximum length', 'Hours.', 1, 168),
          num(['client_idle_hours'], 'Client users, idle timeout', 'Hours without activity.', 1, 168),
          num(['client_absolute_days'], 'Client users, maximum length', 'Days.', 1, 90),
        ]}
      />
    </Gatekeeper>
  )
}

function AntivirusExtra({ h }: { h: Handle }) {
  const reachable = h.get(['clamd_reachable'])
  const updated = h.get(['signatures_updated_at']) as string | null | undefined
  return (
    <div className="cert" role="status">
      <Icon name="shield-check" size="lg" />
      <div className="text">
        <b>ClamAV</b>
        <br />
        <span className="muted">Virus definitions updated {updated ? formatDate(updated) : 'never'}</span>
      </div>
      {reachable === true ? <Badge variant="success" icon="circle-check">Running</Badge> : <Badge variant="warning" icon="triangle-alert">Not reachable</Badge>}
    </div>
  )
}

function EmailExtra() {
  const [to, setTo] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)
  async function send() {
    setBusy(true)
    setResult(null)
    try {
      const r = unwrap(await client.POST('/admin/settings/email/test', { body: { to: to.trim() } }))
      setResult(r.sent ? { ok: true, text: `Test email sent to ${to.trim()}.` } : { ok: false, text: r.error ?? 'The test email could not be sent.' })
    } catch (e) {
      setResult({ ok: false, text: errorMessage(e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div style={{ marginTop: 'var(--space-4)' }}>
      <div className="field" style={{ maxWidth: 480 }}>
        <label htmlFor="email-test-to">Send a test email to</label>
        <div style={{ display: 'flex', gap: 'var(--space-2)' }}>
          <input id="email-test-to" className="input" type="email" value={to} onChange={(e) => setTo(e.target.value)} />
          <Button disabled={busy || !to.trim()} onClick={() => void send()}>{busy ? 'Sending' : 'Send test'}</Button>
        </div>
        <span className="help">Uses the saved settings. Save your changes first.</span>
      </div>
      {result && <Banner tone={result.ok ? 'success' : 'danger'}>{result.text}</Banner>}
    </div>
  )
}

const TLS: { id: string; title: string; desc: string; badge?: string; danger?: boolean }[] = [
  { id: 'acme', title: 'Automatic HTTPS with Let’s Encrypt', desc: 'Gets and renews a certificate for your web address. Needs ports 80 and 443 open to the internet.', badge: 'Recommended' },
  { id: 'selfsigned', title: 'Self-signed certificate', desc: 'Encrypts traffic on an IP address or internal name. People must trust the certificate once in their browser.' },
  { id: 'http', title: 'No encryption (plain HTTP)', desc: 'For a server reachable only on a local network.', danger: true },
  { id: 'external', title: 'Behind your own reverse proxy', desc: 'Your proxy handles HTTPS and forwards requests to this server. Set its trusted addresses on the server.' },
]

function PortInput({ h, path, label, width = 96 }: { h: Handle; path: string[]; label: string; width?: number }) {
  const v = h.get(path)
  const key = path.join('.')
  h.rows.current.add(key)
  const error = h.fieldErrs[key]
  return (
    <div className="proto-row">
      <label className="muted" style={{ fontSize: 'var(--text-sm)' }}>{label}</label>
      <input
        className="input input--sm"
        style={{ width, textAlign: 'right' }}
        type="number"
        min={1}
        max={65535}
        aria-label={label}
        aria-invalid={error ? true : undefined}
        value={typeof v === 'number' ? v : ''}
        onChange={(e) => {
          const empty = e.target.value === ''
          h.markBlank(path, empty)
          h.set(path, empty ? null : Number(e.target.value))
        }}
      />
      {error && <FieldError>{error}</FieldError>}
    </div>
  )
}

function ProtocolsScreen() {
  const proto = useSection('protocols')
  const tr = useSection('transport')
  const status = useQuery({ queryKey: ['admin', 'transport-status'], queryFn: async () => unwrap(await client.GET('/admin/transport/status')) })
  const toast = useToast()
  const mode = tr.get(['tls_mode']) as string | undefined
  const cert = status.data?.certificate ?? (tr.get(['certificate']) as { not_after?: string | null; auto_renew?: boolean; valid?: boolean } | undefined)
  const ftpOn = proto.get(['ftp', 'enabled']) === true
  const pending = tr.get(['pending_apply']) === true || proto.get(['pending_apply']) === true
  const fp = proto.get(['sftp', 'host_key_fingerprint']) as string | undefined
  const dav = proto.get(['webdav', 'url']) as string | undefined
  const row = (key: string, label: string, help: string, body?: ReactNode, locked?: boolean) => (
    <FormRow label={label} help={help} htmlFor={`proto-${key}`} wide locked={locked}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-4)', flexWrap: 'wrap' }}>
        <Switch id={`proto-${key}`} aria-label={label} checked={proto.get([key, 'enabled']) === true} onChange={(e) => proto.set([key, 'enabled'], e.target.checked)} />
        {body}
      </div>
    </FormRow>
  )
  return (
    <Gatekeeper handles={[tr, proto]}>
      {pending && (
        <Banner tone="warning" icon="terminal">
          <b>Changes are saved but not applied yet.</b> Run <code className="code-inline">easyftp apply</code> on the server to restart the listeners and certificates with these settings.
        </Banner>
      )}
      <section className="settings-section" aria-labelledby="web-h">
        <h2 id="web-h">Web address and encryption</h2>
        <p>The address people use to reach the portal, and how the connection is protected.</p>
        <div className="field" style={{ maxWidth: 480, marginBottom: 'var(--space-4)' }}>
          <label htmlFor="public-url">Public web address</label>
          <input id="public-url" className="input" value={String(tr.get(['public_url']) ?? '')} onChange={(e) => tr.set(['public_url'], e.target.value)} />
          <span className="help">Used in links, invitation emails and connection instructions.</span>
        </div>
        <div className="label" id="tls-l" style={{ marginBottom: 'var(--space-2)' }}>Encryption</div>
        <div className="tls-grid" role="radiogroup" aria-labelledby="tls-l">
          {TLS.map((t) => (
            <RadioCard
              key={t.id}
              name="tls"
              value={t.id}
              checked={mode === t.id}
              onChange={() => tr.set(['tls_mode'], t.id)}
              title={t.title}
              badge={t.badge ? <Badge variant="accent">{t.badge}</Badge> : undefined}
              description={t.desc}
              danger={t.danger}
            />
          ))}
        </div>
        {mode === 'http' && (
          <div className="note--danger" role="note" style={{ marginTop: 'var(--space-3)' }}>
            <Icon name="triangle-alert" />
            <span>Passwords and files travel unencrypted. Only use this on a trusted local network. It also needs <code>EASYFTP_ALLOW_INSECURE_HTTP=true</code> on the server.</span>
          </div>
        )}
        <div className="cert" role="status">
          <Icon name="shield-check" size="lg" />
          <div className="text">
            <b>Certificate</b>
            <br />
            <span className="muted">
              {cert?.not_after
                ? `Valid until ${formatDate(cert.not_after)}${cert.auto_renew ? ' · renews automatically' : ''}`
                : mode === 'acme'
                  ? 'Issued and renewed automatically by Let’s Encrypt'
                  : mode === 'selfsigned'
                    ? 'Self-signed, created and renewed automatically on the server'
                    : mode === 'external'
                      ? 'Handled by your reverse proxy'
                      : 'No certificate in use'}
            </span>
          </div>
          {cert?.valid === true ? <Badge variant="success" icon="circle-check">Valid</Badge> : cert?.valid === false ? <Badge variant="danger" icon="triangle-alert">Not valid</Badge> : null}
        </div>
      </section>
      <section className="settings-section" aria-labelledby="proto-h">
        <h2 id="proto-h">File transfer protocols</h2>
        <p>Which apps can connect with a person's portal username and password.</p>
        <div style={{ borderTop: '1px solid var(--border)' }}>
          {row('sftp', 'SFTP', 'Encrypted file transfer for WinSCP, FileZilla and scripts.', (
            <>
              <PortInput h={proto} path={['sftp', 'port']} label="SFTP port" />
              {fp && <CopyField value={fp} label="host key fingerprint" onCopied={() => toast.show({ message: 'Copied.' })} />}
            </>
          ))}
          {row('ftps', 'FTPS', 'FTP with explicit TLS. Clients must start encryption before signing in.', (
            <>
              <PortInput h={proto} path={['ftps', 'port']} label="FTPS port" />
              <PortInput h={proto} path={['ftps', 'passive_port_min']} label="Passive ports from" width={96} />
              <PortInput h={proto} path={['ftps', 'passive_port_max']} label="Passive ports to" width={96} />
            </>
          ))}
          {row('ftp', 'Plain FTP', 'Off by default. Sends passwords and files unencrypted.', <PortInput h={proto} path={['ftp', 'port']} label="FTP port" />)}
          {ftpOn && (
            <div className="note--danger" role="note" style={{ margin: 'var(--space-2) 0' }}>
              <Icon name="triangle-alert" />
              <span>Plain FTP is on. Passwords and files travel unencrypted. Turning it on is recorded in the audit log and a warning shows on every admin page.</span>
            </div>
          )}
          {row('webdav', 'WebDAV', 'Map a project as a network drive in Windows Explorer or macOS Finder.', dav ? <CopyField value={dav} label="WebDAV address" onCopied={() => toast.show({ message: 'Copied.' })} /> : null)}
        </div>
      </section>
    </Gatekeeper>
  )
}

/** Demo data: seed a single demo client/project/"Demo" folder, or remove all of it. */
function DemoDataScreen() {
  const qc = useQueryClient()
  const toast = useToast()
  const reauth = useReauth()
  const key = ['admin', 'demo-data']
  const q = useQuery({ queryKey: key, queryFn: async () => unwrap(await client.GET('/admin/demo-data')) })
  const [confirming, setConfirming] = useState(false)
  const [busy, setBusy] = useState(false)

  async function add() {
    setBusy(true)
    try {
      const st = unwrap(await client.POST('/admin/demo-data', {}))
      qc.setQueryData(key, st)
      toast.show({ message: 'Demo data added.' })
    } catch (e) {
      toast.show({ message: errorMessage(e) })
    } finally {
      setBusy(false)
    }
  }

  async function remove() {
    setConfirming(false)
    setBusy(true)
    try {
      await reauth(async () => unwrap(await client.DELETE('/admin/demo-data', {})))
      await q.refetch()
      toast.show({ message: 'Demo data deleted.' })
    } catch (e) {
      toast.show({ message: errorMessage(e) })
    } finally {
      setBusy(false)
    }
  }

  if (q.isError)
    return (
      <Banner tone="danger" actions={<Button size="sm" onClick={() => void q.refetch()}>Try again</Button>}>
        {errorMessage(q.error)}
      </Banner>
    )
  const st = q.data
  return (
    <section className="settings-section" aria-labelledby="demo-h">
      <h2 id="demo-h">Demo data</h2>
      <p>Fill the portal with a sample client, project and a “Demo” folder of example files to explore the features. Everything it creates can be removed again in one step.</p>
      {!st ? (
        <Loading />
      ) : !st.present ? (
        <div style={{ borderTop: '1px solid var(--border)', paddingTop: 'var(--space-4)' }}>
          <Button variant="primary" disabled={busy} onClick={() => void add()}>{busy ? 'Adding' : 'Add demo data'}</Button>
        </div>
      ) : (
        <div style={{ borderTop: '1px solid var(--border)', paddingTop: 'var(--space-4)' }}>
          <p>
            <b>Demo data is present.</b> {st.projects} {st.projects === 1 ? 'project' : 'projects'}, {st.files} {st.files === 1 ? 'file' : 'files'}.
          </p>
          <Button variant="danger" disabled={busy} onClick={() => setConfirming(true)}>{busy ? 'Deleting' : 'Delete all demo data'}</Button>
        </div>
      )}
      <ConfirmDialog
        open={confirming}
        onClose={() => setConfirming(false)}
        onConfirm={() => void remove()}
        title="Delete all demo data"
        confirmLabel="Delete demo data"
        destructive
      >
        <p>This permanently removes the demo client, its users and the demo project with all its files. It cannot be undone.</p>
      </ConfirmDialog>
    </section>
  )
}

function SectionScreen({ id }: { id: NavId }) {
  switch (id) {
    case 'demo':
      return <DemoDataScreen />
    case 'protocols':
      return <ProtocolsScreen />
    case 'security':
      return <SecurityScreen />
    case 'sharing':
      return (
        <SimpleScreen
          section="sharing"
          title="Sharing"
          intro="Share links let people send files to someone outside the portal."
          fields={[
            sw(['enabled'], 'Share links', 'Turn off to stop all sharing, including links that already exist.'),
            sw(['allow_upload_requests'], 'Upload requests', 'Let people collect files from outsiders without a sign-in.'),
            sw(['require_expiry'], 'Links must expire'),
            num(['max_expiry_days'], 'Longest expiry', 'Days.', 1, 3650),
            sw(['require_password'], 'Links must have a password'),
          ]}
        />
      )
    case 'antivirus':
      return (
        <SimpleScreen
          section="antivirus"
          title="Virus scanning"
          intro="Files are scanned with ClamAV when they are uploaded."
          fields={[
            sw(['enabled'], 'Scan uploads'),
            { path: ['scan_mode'], label: 'When to scan', kind: 'select', options: [['hold_until_scanned', 'Hold files until scanned'], ['async', 'Scan in the background']] },
            size(['max_scan_bytes'], 'Largest file to scan', 'Files larger than this are not scanned. Up to 2 GB.'),
            { path: ['oversize_policy'], label: 'Files over that size', kind: 'select', options: [['skip', 'Skip the scan'], ['hold', 'Hold for review']] },
          ]}
          extra={(h) => <AntivirusExtra h={h} />}
        />
      )
    case 'email':
      return (
        <SimpleScreen
          section="email"
          title="Email"
          intro="Invitations, password resets and notifications are sent through this SMTP server."
          fields={[
            sw(['enabled'], 'Send email'),
            { path: ['smtp_host'], label: 'SMTP server', kind: 'text' },
            num(['smtp_port'], 'Port', undefined, 1, 65535),
            { path: ['smtp_security'], label: 'Encryption', kind: 'select', options: [['starttls', 'STARTTLS'], ['tls', 'TLS'], ['none', 'None']] },
            { path: ['smtp_username'], label: 'Username', kind: 'text' },
            { path: ['smtp_password'], label: 'Password', kind: 'secret', help: 'Never shown. Leave blank to keep the current password.' },
            { path: ['from_address'], label: 'From address', kind: 'text' },
            { path: ['from_name'], label: 'From name', kind: 'text' },
          ]}
          extra={() => <EmailExtra />}
        />
      )
    case 'upload':
      return (
        <SimpleScreen
          section="upload"
          title="Uploads"
          fields={[
            size(['max_file_bytes'], 'Largest file', 'Leave empty for no limit.', true),
            num(['chunk_mib'], 'Upload chunk size', 'MiB.', 32, 64),
            num(['max_concurrent_uploads'], 'Uploads at once per person', undefined, 1, 32),
            num(['abandon_after_hours'], 'Discard unfinished uploads after', 'Hours.', 1, 720),
            { path: ['default_conflict'], label: 'When a name already exists', kind: 'select', options: [['prompt', 'Ask'], ['replace', 'Replace'], ['keep_both', 'Keep both'], ['skip', 'Skip']] },
            { path: ['denied_extensions'], label: 'Blocked file types', kind: 'list', help: 'Comma separated.' },
            { path: ['allowed_extensions'], label: 'Only allow file types', kind: 'list', help: 'Comma separated. Leave empty to allow all.' },
          ]}
        />
      )
    case 'storage':
      return (
        <SimpleScreen
          section="storage"
          title="Storage"
          fields={[
            num(['disk_free_floor_percent'], 'Stop uploads when free space falls below', 'Percent of the disk.', 0, 100),
            size(['protocol_copy_max_bytes'], 'Largest copy through a transfer app', undefined),
            sw(['allow_unversioned'], 'Allow overwriting without keeping a version'),
            { path: ['trash_fail_mode'], label: 'If the trash cannot be written', kind: 'select', options: [['deny', 'Refuse the delete'], ['allow_unrecoverable_audited', 'Delete anyway and record it']] },
            num(['downloads_max_mbps'], 'Download speed limit', 'Megabits per second. Leave empty for no limit.', 1, undefined, true),
            sw(['clients_can_create_projects'], 'Let client masters create projects', 'The client master of each client can start a project for their own company. Team members cannot.'),
            size(['client_project_quota_bytes'], 'Storage limit for projects clients create', 'Applied to each new project a client creates. Leave empty for no limit.', true),
          ]}
        />
      )
    case 'retention':
      return (
        <SimpleScreen
          section="retention"
          title="Retention"
          fields={[
            num(['trash_days'], 'Keep deleted files for', 'Days.', 0, 3650),
            num(['version_keep_count'], 'Keep this many versions', undefined, 1, 1000),
            num(['version_keep_days'], 'Keep versions for', 'Days.', 0, 3650),
            { path: ['version_rule'], label: 'Remove a version when', kind: 'select', options: [['any', 'Either limit is passed'], ['all', 'Both limits are passed']] },
            num(['quarantine_days'], 'Keep quarantined files for', 'Days.', 1, 3650),
          ]}
        />
      )
    case 'audit':
      return (
        <SimpleScreen
          section="audit"
          title="Audit settings"
          fields={[num(['retention_years'], 'Keep audit records for', 'Years.', 1, 50), num(['hot_retention_months'], 'Keep searchable for', 'Months.', 1, 600)]}
        />
      )
    default:
      return (
        <SimpleScreen
          section="backup"
          title="Backups"
          fields={[sw(['enabled'], 'Scheduled backups'), { path: ['schedule_cron'], label: 'Schedule', kind: 'text', help: 'Cron expression.' }, num(['keep_count'], 'Backups to keep', undefined, 1, 1000)]}
          extra={(h) => {
            const last = h.get(['last_success_at']) as string | null | undefined
            return <p className="help" style={{ marginTop: 'var(--space-3)' }}>Last successful backup: {last ? formatDate(last) : 'never'}.</p>
          }}
        />
      )
  }
}

// Section ids that share a screen with another one.
const SCREEN_OF: Partial<Record<Section, Section>> = { transport: 'protocols', session: 'security' }

function SettingsContent() {
  const s = useSession()
  const params = useParams({ strict: false }) as { section?: string }
  const allowed = SECTIONS.filter((x) => can(s, x.cap))
  const raw = params.section as Section | undefined
  const current = allowed.find((x) => x.id === (raw && SCREEN_OF[raw]) || x.id === raw)
  if (!current) return <NotFoundPage />
  return (
    <div className="page page--wide" style={{ paddingBottom: 0 }}>
      <div className="page-title">
        <div>
          <h1>Settings</h1>
          <p>Portal-wide options.</p>
        </div>
      </div>
      <div className="settings-layout">
        <nav className="subnav" aria-label="Settings sections">
          {allowed.map((x) => (
            <Link key={x.id} to="/admin/settings/$section" params={{ section: x.id }} activeProps={{ className: 'is-active', 'aria-current': 'page' }}>
              {x.label}
            </Link>
          ))}
        </nav>
        <div>
          <SectionScreen key={current.id} id={current.id} />
        </div>
      </div>
    </div>
  )
}

export function SettingsPage() {
  return (
    <AdminPage caps={['settings.manage', 'protocols.manage', 'security.manage', 'audit.settings', 'projects.manage']}>
      <SettingsContent />
    </AdminPage>
  )
}
