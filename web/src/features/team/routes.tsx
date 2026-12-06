import type { AnyRoute } from '@tanstack/react-router'

// Client team (master manages members and their project access) and client activity.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
// Import rootRoute / shellRoute from '../../routes/tree'.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = []
