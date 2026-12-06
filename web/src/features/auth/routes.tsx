import type { AnyRoute } from '@tanstack/react-router'

// Public sign-in flows: invitation accept, forgot password, reset password.
// publicRoutes: children of rootRoute (no sign-in). shellRoutes: children of shellRoute (signed in).
// Import rootRoute / shellRoute from '../../routes/tree'.
export const publicRoutes: AnyRoute[] = []
export const shellRoutes: AnyRoute[] = []
