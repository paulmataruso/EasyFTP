export interface Branding {
  companyName: string
  logoUrl: string
  supportLine: { text: string; email?: string; phone?: string } | null
}

const DEFAULTS: Branding = {
  companyName: 'Your company',
  logoUrl: '/logo.svg',
  supportLine: null,
}

// TODO(Phase 8): fetch GET /api/v1/branding (logo URL, company name, brand colours,
// support line) and inject the derived --brand-* tokens. Static defaults until then.
export function useBranding(): Branding {
  return DEFAULTS
}
