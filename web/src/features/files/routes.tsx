import type { AnyRoute } from '@tanstack/react-router'

// Home, project file browser, recent, starred, trash, previews, uploads.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
// Import rootRoute / shellRoute from '../../routes/tree'.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = []
