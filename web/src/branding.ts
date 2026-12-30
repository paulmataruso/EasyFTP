// SPDX-License-Identifier: AGPL-3.0-only

import { useSyncExternalStore } from "react";
import { client } from "./api/client";
import type { components } from "./api/schema";

type BrandTokens = components["schemas"]["BrandTokens"];

export interface Branding {
  companyName: string;
  /** Sign-in page tagline; empty when none is set. */
  tagline: string;
  logoUrl: string;
  /** Dark-theme logo; equals logoUrl when none was uploaded. */
  logoDarkUrl: string;
  /** App header wordmark: the uploaded wordmark, else the uploaded logo, else the EasyFTP wordmark. */
  wordmarkUrl: string;
  wordmarkDarkUrl: string;
  supportLine: { text: string; email?: string; phone?: string } | null;
}

const DEFAULTS: Branding = {
  companyName: "Your company",
  tagline: "",
  logoUrl: "/logo.svg",
  logoDarkUrl: "/logo-dark.svg",
  wordmarkUrl: "/wordmark.svg",
  wordmarkDarkUrl: "/wordmark-dark.svg",
  supportLine: null,
};

/** Maps one theme's derived tokens onto the --brand-* custom properties (see tokens.css); `sfx` is '' or '-dark'. */
function brandVars(t: BrandTokens, sfx: string, hex?: string): string[] {
  const out = [
    `--brand-bg${sfx}:${t.action_bg}`,
    `--brand-bg-hover${sfx}:${t.action_bg_hover ?? t.action_bg}`,
    `--brand-on${sfx}:${t.action_fg}`,
    `--brand-fg${sfx}:${t.link}`,
    `--brand-subtle${sfx}:${t.selection_bg}`,
    `--brand-subtle-hover${sfx}:${t.selection_bg}`,
  ];
  if (t.border) out.push(`--brand-border${sfx}:${t.border}`);
  if (hex) out.push(`--brand:${hex}`);
  return out;
}

/** The one place the published brand colour reaches the CSS: a <style> block that overrides the default --brand-* set. */
export function applyBrandTokens(
  data: Pick<components["schemas"]["Branding"], "brand_color" | "tokens">,
) {
  if (typeof document === "undefined") return;
  const { light, dark } = data.tokens;
  const css = `:root{${[...brandVars(light, "", data.brand_color), ...brandVars(dark, "-dark")].join(";")}}`;
  let el = document.getElementById("brand-tokens");
  if (!el) {
    el = document.createElement("style");
    el.id = "brand-tokens";
    document.head.appendChild(el);
  }
  el.textContent = css;
}

let current: Branding = DEFAULTS;
let started = false;
const listeners = new Set<() => void>();

function publish(next: Branding) {
  current = next;
  listeners.forEach((l) => l());
}

/** Fetches the published branding and applies it. Resolves false when it could not be loaded (defaults/previous values stay). */
async function fetchBranding(): Promise<boolean> {
  try {
    const { data } = await client.GET("/branding");
    if (!data) return false;
    applyBrandTokens(data);
    const email = data.support_email ?? undefined;
    const phone = data.support_phone ?? undefined;
    publish({
      companyName: data.company_name,
      tagline: (data.tagline ?? "").trim(),
      logoUrl: data.logo_url ?? DEFAULTS.logoUrl,
      logoDarkUrl: data.logo_dark_url ?? data.logo_url ?? DEFAULTS.logoDarkUrl,
      wordmarkUrl: data.wordmark_url ?? data.logo_url ?? DEFAULTS.wordmarkUrl,
      wordmarkDarkUrl:
        data.wordmark_dark_url ??
        data.wordmark_url ??
        data.logo_dark_url ??
        data.logo_url ??
        DEFAULTS.wordmarkDarkUrl,
      supportLine:
        email || phone
          ? {
              text: `Need help? Contact ${data.company_name} support:`,
              email,
              phone,
            }
          : null,
    });
    return true;
  } catch {
    return false;
  }
}

/** Loads GET /branding on first use (public, ETag-cached by the browser). A failed load is retried on the next subscribe. */
function load() {
  if (started) return;
  started = true;
  // The unit tests render screens without an API; they stub fetch for the calls they assert on.
  if (import.meta.env.MODE === "test") return;
  void fetchBranding().then((ok) => {
    if (!ok) started = false;
  });
}

/** Re-fetches the published branding into the running app (after publishing or resetting it). */
export async function reloadBranding(): Promise<void> {
  started = true;
  if (!(await fetchBranding())) started = false;
}

function subscribe(cb: () => void) {
  listeners.add(cb);
  load();
  return () => {
    listeners.delete(cb);
  };
}

export function useBranding(): Branding {
  return useSyncExternalStore(
    subscribe,
    () => current,
    () => DEFAULTS,
  );
}
