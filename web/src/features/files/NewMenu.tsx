import { useRef, useState } from 'react'
import { Icon } from '../../components/Icon'
import { DropdownMenu, type MenuEntry } from '../../components/ui'
import { useCurrentFolderRoute, useFolderContext } from './hooks'
import { NewFolderDialog } from './NodeDialogs'
import { entriesFromInput, startUploads } from './startUploads'
import { Toasts } from './useNotify'
import { UploadHost } from './UploadHost'

// Sidebar "New" button (upload files, upload folder, new folder). Also mounts the global upload panel.
export function NewMenu() {
  return (
    <Toasts>
      <NewMenuInner />
      <UploadHost />
    </Toasts>
  )
}

function NewMenuInner() {
  const route = useCurrentFolderRoute()
  const folder = useFolderContext(route?.projectId, route?.path ?? '')
  const ctx = route ? folder.data : undefined
  const [newFolder, setNewFolder] = useState(false)
  const files = useRef<HTMLInputElement>(null)
  const dirs = useRef<HTMLInputElement>(null)

  const canUpload = !!ctx && ctx.permissions.includes('upload')
  const canMkdir = !!ctx && ctx.permissions.includes('create_dirs')

  const dest = ctx ? { projectId: ctx.projectId, parentId: ctx.folderId, label: ctx.name } : null
  const onPicked = (list: FileList | null) => {
    if (!list || list.length === 0 || !dest) return
    void startUploads(entriesFromInput(list), dest)
  }

  const hint: MenuEntry[] = !canUpload && !canMkdir ? [{ type: 'label', label: ctx ? 'You can\u2019t add files here' : 'Open a project folder to add files' }] : []
  const items: MenuEntry[] = [
    ...hint,
    { id: 'upload-files', label: 'Upload files', icon: 'upload', disabled: !canUpload, onSelect: () => files.current?.click() },
    { id: 'upload-folder', label: 'Upload folder', icon: 'folder-input', disabled: !canUpload, onSelect: () => dirs.current?.click() },
    { type: 'separator', id: 'sep' },
    { id: 'new-folder', label: 'New folder', icon: 'folder-plus', disabled: !canMkdir, onSelect: () => setNewFolder(true) },
  ]

  return (
    <>
      <DropdownMenu
        label="New"
        items={items}
        trigger={(p) => (
          <button {...p} className="btn btn--new btn--primary" type="button">
            <Icon name="plus" size="lg" />
            New
          </button>
        )}
      />
      <input
        ref={files}
        type="file"
        multiple
        hidden
        aria-label="Upload files"
        onChange={(e) => {
          onPicked(e.target.files)
          e.target.value = ''
        }}
      />
      <input
        ref={dirs}
        type="file"
        hidden
        aria-label="Upload folder"
        {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
        onChange={(e) => {
          onPicked(e.target.files)
          e.target.value = ''
        }}
      />
      {newFolder && ctx && <NewFolderDialog projectId={ctx.projectId} parentId={ctx.folderId} onClose={() => setNewFolder(false)} />}
    </>
  )
}
