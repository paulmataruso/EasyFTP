// SPDX-License-Identifier: AGPL-3.0-only

import { useState, type ReactNode } from 'react'
import { Icon } from '../Icon'
import {
  Avatar,
  Badge,
  Banner,
  Breadcrumbs,
  Button,
  ChannelTag,
  Checkbox,
  Chip,
  ConfirmDialog,
  CopyField,
  DataTable,
  DetailsPanel,
  Dialog,
  DropdownMenu,
  DropOverlay,
  EmptyState,
  FieldError,
  FilterChip,
  FormRow,
  HelpText,
  IconButton,
  KeyValue,
  Pager,
  PasswordField,
  Progress,
  Radio,
  RadioCard,
  Seg,
  SelectionBar,
  Select,
  Skeleton,
  Status,
  Switch,
  Tabs,
  TabPanel,
  TextField,
  Tiles,
  Toast,
  ToastProvider,
  Toolbar,
  ToolbarSpacer,
  UploadPanel,
  useToast,
  type MenuEntry,
  type SortState,
  type UploadFile,
} from './index'

interface Row {
  id: string
  name: string
  modified: string
  by: string
  size: string
}

const ROWS: Row[] = [
  { id: 'a', name: 'A-001 Cover Sheet.pdf', modified: 'Dec 4, 2026', by: 'Marcus Lee', size: '2.1 MB' },
  { id: 'b', name: 'A-101 Ground Floor Plan.pdf', modified: 'Dec 4, 2026', by: 'Marcus Lee', size: '18.4 MB' },
  { id: 'c', name: 'A-102 Level 2 Floor Plan.pdf', modified: 'Dec 3, 2026', by: 'Dana Whitfield', size: '17.9 MB' },
  { id: 'd', name: 'A-201 Building Elevations.pdf', modified: 'Nov 28, 2026', by: 'Marcus Lee', size: '9.6 MB' },
]

const MENU: MenuEntry[] = [
  { type: 'label', label: 'Actions' },
  { id: 'open', label: 'Open', icon: 'eye', hint: 'Enter' },
  { id: 'dl', label: 'Download', icon: 'download' },
  { id: 'move', label: 'Move', icon: 'folder-input', disabled: true },
  { type: 'separator' },
  { id: 'del', label: 'Delete', icon: 'trash-2', danger: true },
]

const UPLOADS: UploadFile[] = [
  { id: '1', name: 'RCX_MEP_Coordination.ifc', status: 'uploading', icon: 'file-box', iconClassName: 'ft-cad', progress: 62, sizeLabel: '1.49 of 2.40 GB', speedLabel: '38.4 MB/s', etaLabel: '25 s left' },
  { id: '2', name: 'L2 Reflected Ceiling Markups.pdf', status: 'connection-lost', iconClassName: 'ft-pdf', progress: 34, message: 'Resuming in 8 s from 34%' },
  { id: '3', name: 'A-501 Wall Types rev D.pdf', status: 'scanning', iconClassName: 'ft-pdf' },
  { id: '4', name: 'A-702 Stair Details.pdf', status: 'waiting', iconClassName: 'ft-pdf', sizeLabel: '8.2 MB' },
  { id: '5', name: 'A-103 Roof Plan.pdf', status: 'done', iconClassName: 'ft-pdf', sizeLabel: '12.0 MB' },
  { id: '6', name: 'Submittal 08 - Roofing.pdf ', status: 'failed', message: 'Name not allowed. Rename the file and add it again.' },
  { id: '7', name: 'Site photos.zip', status: 'paused', icon: 'file-archive', iconClassName: 'ft-archive', progress: 48 },
]

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="panel" aria-label={title}>
      <div className="panel__head">
        <h2>{title}</h2>
      </div>
      <div className="panel__body" style={{ display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>
        {children}
      </div>
    </section>
  )
}

function Row2({ children }: { children: ReactNode }) {
  return <div style={{ display: 'flex', gap: 'var(--space-3)', alignItems: 'center', flexWrap: 'wrap' }}>{children}</div>
}

function ToastDemo() {
  const toast = useToast()
  return (
    <Row2>
      <Button onClick={() => toast.show({ message: 'Moved 3 items to Superseded', icon: 'folder-input', actionLabel: 'Undo' })}>Show toast</Button>
      <Toast message="Link copied" />
    </Row2>
  )
}

/** Dev-only: renders every UI component with sample data. Not wired into the router. */
export function Gallery() {
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set(['b']))
  const [sort, setSort] = useState<SortState>({ columnId: 'name', direction: 'ascending' })
  const [view, setView] = useState<'list' | 'grid'>('list')
  const [tab, setTab] = useState('details')
  const [pageTab, setPageTab] = useState('one')
  const [dialog, setDialog] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [on, setOn] = useState(true)
  const [tls, setTls] = useState('auto')
  const [uploadsCollapsed, setUploadsCollapsed] = useState(false)
  const [files, setFiles] = useState(UPLOADS)
  const [tileSel, setTileSel] = useState<ReadonlySet<string>>(new Set())
  const [check, setCheck] = useState(false)

  const sorted = [...ROWS].sort((x, y) => {
    const k = sort.columnId as keyof Row
    const r = x[k].localeCompare(y[k], undefined, { numeric: true })
    return sort.direction === 'ascending' ? r : -r
  })

  return (
    <ToastProvider>
      <div className="page page--wide">
        <div className="page-title">
          <div>
            <h1>Component gallery</h1>
            <p>Every UI component with sample data, for visual checks.</p>
          </div>
        </div>
        <div className="stack">
          <Section title="Buttons">
            <Row2>
              <Button variant="primary" icon="upload">Upload</Button>
              <Button>Default</Button>
              <Button variant="ghost">Ghost</Button>
              <Button variant="danger">Delete</Button>
              <Button variant="danger-quiet" icon="trash-2">Delete quietly</Button>
              <Button disabled>Disabled</Button>
              <Button size="sm">Small</Button>
              <Button size="lg" variant="primary">Large</Button>
              <Button size="new" variant="primary" icon="plus">New</Button>
            </Row2>
            <Row2>
              <IconButton icon="circle-help" aria-label="Help" />
              <IconButton icon="bell" aria-label="Notifications, 2 unread" pip />
              <IconButton icon="panel-right" aria-label="Details" active aria-pressed />
              <IconButton icon="x" size="sm" aria-label="Close" />
              <Seg label="View" value={view} onChange={setView} options={[{ value: 'list', icon: 'list', ariaLabel: 'List view' }, { value: 'grid', icon: 'layout-grid', ariaLabel: 'Grid view' }]} />
            </Row2>
          </Section>

          <Section title="Badges, status, avatars, channels">
            <Row2>
              <Badge>Neutral</Badge>
              <Badge variant="success" icon="shield-check">Clean</Badge>
              <Badge variant="warning">Warning</Badge>
              <Badge variant="danger">Quarantined</Badge>
              <Badge variant="info">Info</Badge>
              <Badge variant="accent">Recommended</Badge>
              <Badge variant="outline">v3</Badge>
            </Row2>
            <Row2>
              <Status>Off</Status>
              <Status tone="ok">Active</Status>
              <Status tone="warn">Degraded</Status>
              <Status tone="bad">Down</Status>
              <Avatar name="Dana Whitfield" size="sm" />
              <Avatar name="Dana Whitfield" />
              <Avatar name="Marcus Lee" size="lg" neutral />
              <ChannelTag channel="Web" />
              <ChannelTag channel="SFTP" />
              <ChannelTag channel="FTPS" />
              <ChannelTag channel="WebDAV" />
            </Row2>
          </Section>

          <Section title="Breadcrumbs, toolbar, chips, menus">
            <Breadcrumbs
              items={[{ label: 'Riverside Clinic Expansion', href: '#' }, { label: '02 Drawings', href: '#' }]}
              current="Architectural"
              currentMenu={MENU}
            />
            <Toolbar label="Filters">
              <FilterChip label="Modified" icon="calendar" value="Last 24 hours" options={[{ id: 'd', label: 'Last 24 hours' }, { id: 'w', label: 'Last 7 days' }]} />
              <FilterChip label="Type" icon="funnel" options={[{ id: 'pdf', label: 'PDF' }, { id: 'img', label: 'Image' }]} />
              <Chip on icon="star">Starred</Chip>
              <Chip>Plain chip</Chip>
              <ToolbarSpacer />
              <DropdownMenu items={MENU} label="More" align="end" trigger={(p) => <IconButton icon="ellipsis" aria-label="More actions" {...p} />} />
            </Toolbar>
            <SelectionBar count={selected.size} onClear={() => setSelected(new Set())}>
              <Button variant="ghost" size="sm" icon="download">Download</Button>
              <Button variant="ghost" size="sm" icon="link">Share link</Button>
              <Button variant="ghost" size="sm" icon="trash-2" className="btn--danger-quiet">Delete</Button>
            </SelectionBar>
          </Section>

          <Section title="Data table and tiles">
            <DataTable
              label="Contents of Architectural"
              rows={sorted}
              getRowId={(r) => r.id}
              getRowLabel={(r) => r.name}
              selectedIds={selected}
              onSelectionChange={setSelected}
              sort={sort}
              onSortChange={setSort}
              rowActions={(r) => (
                <>
                  <IconButton icon="download" size="sm" aria-label={`Download ${r.name}`} />
                  <IconButton icon="ellipsis" size="sm" aria-label={`More actions for ${r.name}`} />
                </>
              )}
              columns={[
                {
                  id: 'name',
                  header: 'Name',
                  sortable: true,
                  cell: (r) => (
                    <div className="cell-name">
                      <Icon name="file-text" className="ft-pdf" />
                      <span className="name">{r.name}</span>
                    </div>
                  ),
                },
                { id: 'modified', header: 'Modified', sortable: true, width: '180px', cell: (r) => r.modified },
                { id: 'by', header: 'Modified by', sortable: true, width: '170px', cell: (r) => r.by },
                { id: 'size', header: 'Size', sortable: true, numeric: true, width: '100px', cell: (r) => r.size },
              ]}
              footer={<span>{ROWS.length} files</span>}
            />
            <Tiles
              label="Files"
              items={ROWS.map((r) => ({ id: r.id, name: r.name, sub: `${r.modified} · ${r.size}`, icon: 'file-text', iconClassName: 'ft-pdf', tag: r.id === 'b' ? 'v3' : undefined }))}
              selectedIds={tileSel}
              onSelectionChange={setTileSel}
            />
            <DataTable
              label="Loading files"
              busy
              plain
              selectable={false}
              rows={[1, 2, 3]}
              getRowId={(n) => String(n)}
              columns={[
                { id: 'n', header: 'Name', cell: () => <Skeleton width={260} /> },
                { id: 'm', header: 'Modified', cell: () => <Skeleton width={90} /> },
              ]}
            />
          </Section>

          <Section title="Details panel and tabs">
            <div style={{ display: 'flex', maxWidth: 'var(--details-w)' }}>
              <DetailsPanel
                id="gallery-details"
                title="A-101 Ground Floor Plan.pdf"
                icon="file-text"
                iconClassName="ft-pdf"
                onClose={() => undefined}
                actions={<><Button size="sm" icon="eye">Open</Button><Button size="sm" icon="download">Download</Button></>}
                tabs={[
                  { id: 'details', label: 'Details', content: <KeyValue items={[{ key: 'Type', value: 'PDF document' }, { key: 'Size', value: <span className="num">18.4 MB</span> }, { key: 'Virus scan', value: <Badge variant="success" icon="shield-check">Clean</Badge> }]} /> },
                  { id: 'versions', label: 'Versions', count: 3, content: <p>Version history.</p> },
                  { id: 'activity', label: 'Activity', content: <p>Recent activity.</p> },
                ]}
                activeTab={tab}
                onTabChange={setTab}
              />
            </div>
            <Tabs variant="page" label="Client sections" idPrefix="g-page" value={pageTab} onChange={setPageTab} tabs={[{ id: 'one', label: 'Overview' }, { id: 'two', label: 'People', count: 4 }, { id: 'three', label: 'Settings' }]} />
            <TabPanel idPrefix="g-page" tabId={pageTab} value={pageTab}>Panel for {pageTab}</TabPanel>
          </Section>

          <Section title="Banners, progress, empty, skeleton, toast">
            <Banner>You can view and download files here. Uploading is turned off for this folder.</Banner>
            <Banner tone="warning" bar actions={<Button size="sm">Retry</Button>}><b>You're offline.</b> Changes can't be saved until the connection returns.</Banner>
            <Banner tone="danger"><b>This file can't be downloaded.</b> The virus scan found a threat.</Banner>
            <Banner tone="success">Saved.</Banner>
            <Progress label="Determinate" value={62} />
            <Progress label="Paused" value={34} tone="warn" />
            <Progress label="Failed" value={20} tone="bad" />
            <Progress label="Indeterminate" />
            <Progress label="Line" value={40} line />
            <Progress label="Storage" value={45.5} meter />
            <EmptyState icon="folder-open" title="This folder is empty" actions={<><Button variant="primary" icon="upload">Upload files</Button><Button icon="folder-plus">New folder</Button></>}>
              Drag files here or use Upload.
            </EmptyState>
            <Row2><Skeleton width={200} /><Skeleton width={90} /></Row2>
            <ToastDemo />
          </Section>

          <Section title="Dialogs">
            <Row2>
              <Button onClick={() => setDialog(true)}>Open dialog</Button>
              <Button variant="danger" onClick={() => setConfirm(true)}>Open confirm</Button>
            </Row2>
            <Dialog open={dialog} onClose={() => setDialog(false)} title="Invite member" footer={<><Button onClick={() => setDialog(false)}>Cancel</Button><Button variant="primary" onClick={() => setDialog(false)}>Send invitation</Button></>}>
              <TextField label="Email address" type="email" />
            </Dialog>
            <ConfirmDialog open={confirm} onClose={() => setConfirm(false)} onConfirm={() => setConfirm(false)} title="Delete 3 items?" confirmLabel="Delete" destructive>
              They move to Trash and can be restored for 30 days.
            </ConfirmDialog>
          </Section>

          <Section title="Form controls">
            <TextField label="Company name" defaultValue="Northgate Construction" help="Shown in browser tabs." />
            <TextField label="Support email" defaultValue="nope" error="Enter a full email address." />
            <PasswordField label="Password" autoComplete="current-password" />
            <Select label="Person" defaultValue="omar"><option value="omar">Omar Haddad</option><option value="dana">Dana Whitfield</option></Select>
            <Row2>
              <Checkbox label="Checked" defaultChecked />
              <Checkbox label="Mixed" indeterminate />
              <Checkbox label="Controlled" checked={check} onChange={(e) => setCheck(e.target.checked)} />
              <Radio name="r" label="Radio one" defaultChecked />
              <Radio name="r" label="Radio two" />
              <Switch label="Share links" checked={on} onChange={(e) => setOn(e.target.checked)} />
              <Switch label="Locked" disabled defaultChecked />
            </Row2>
            <fieldset className="fieldset">
              <legend>TLS</legend>
              <RadioCard name="tls" title="Automatic HTTPS" badge={<Badge variant="accent">Recommended</Badge>} description="Gets and renews a certificate." checked={tls === 'auto'} onChange={() => setTls('auto')} />
              <RadioCard name="tls" title="Your own proxy" description="Your proxy handles HTTPS." checked={tls === 'proxy'} onChange={() => setTls('proxy')} />
              <RadioCard name="tls" title="No encryption" danger description="Only on a trusted local network." checked={tls === 'none'} onChange={() => setTls('none')} />
            </fieldset>
            <FieldError>Standalone error text</FieldError>
            <HelpText>Standalone help text</HelpText>
            <FormRow label="Share links" help="People here can send links to files they can download." htmlFor="g-sw"><Switch id="g-sw" defaultChecked /></FormRow>
            <FormRow label="WebDAV address" wide><CopyField label="WebDAV address" value="https://files.northgate.example/dav/" /></FormRow>
            <Pager summary={<>1–14 of <span className="num">1,284</span> events today</>} hasPrevious={false} hasNext />
          </Section>

          <Section title="Uploads and drop overlay">
            <div className="state-well" style={{ position: 'relative', minHeight: 220 }}>
              <DropOverlay fileCount={3} destination="Riverside Clinic Expansion › 02 Drawings › Architectural" note="Files with the same name become a new version." />
            </div>
            <p className="meta">The upload panel is fixed to the bottom right of the window.</p>
          </Section>
        </div>
      </div>
      <UploadPanel
        files={files}
        collapsed={uploadsCollapsed}
        onCollapsedChange={setUploadsCollapsed}
        destination="Architectural"
        summaryLeft="1.4 GB left"
        summaryEta="about 40 s"
        onPauseAll={() => undefined}
        onClose={() => setFiles([])}
        onPause={(id) => setFiles((fs) => fs.map((f) => (f.id === id ? { ...f, status: 'paused' } : f)))}
        onResume={(id) => setFiles((fs) => fs.map((f) => (f.id === id ? { ...f, status: 'uploading' } : f)))}
        onRetry={(id) => setFiles((fs) => fs.map((f) => (f.id === id ? { ...f, status: 'uploading', message: undefined } : f)))}
        onRemove={(id) => setFiles((fs) => fs.filter((f) => f.id !== id))}
        onShowInFolder={() => undefined}
      />
    </ToastProvider>
  )
}
