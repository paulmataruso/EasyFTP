import { Icon } from '../../components/Icon'

// Sidebar "New" button (upload files, upload folder, new folder). Owned by the files area.
export function NewMenu() {
  return (
    <button className="btn btn--new btn--primary" type="button" aria-haspopup="menu" disabled>
      <Icon name="plus" size="lg" />
      New
    </button>
  )
}
