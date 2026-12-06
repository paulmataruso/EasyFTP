import type { AnyRoute } from '@tanstack/react-router'

// Company-side administration: dashboard, clients, projects, people, settings.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
// Import rootRoute / shellRoute from '../../routes/tree'.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = []
