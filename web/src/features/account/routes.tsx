import type { AnyRoute } from '@tanstack/react-router'

// Account settings, sessions, connection info for SFTP/FTPS/WebDAV, notification preferences.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
// Import rootRoute / shellRoute from '../../routes/tree'.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = []
