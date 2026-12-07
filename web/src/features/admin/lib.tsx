// SPDX-License-Identifier: AGPL-3.0-only

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ApiError, client, setCsrfToken, unwrap } from "../../api/client";
import { can, useSession, sessionQuery, type Capability } from "../../session";
import { NotFoundPage } from "../../routes/NotFound";
import {
  Banner,
  Button,
  Dialog,
  PasswordField,
  Badge,
  type BadgeVariant,
} from "../../components/ui";
import { useQueryClient } from "@tanstack/react-query";

/** Renders the not-found page unless the session holds at least one of the capabilities (never a 403 page). */
export function Gate({
  caps,
  children,
}: {
  caps: Capability[];
  children: ReactNode;
}) {
  const s = useSession();
  if (!caps.some((c) => can(s, c))) return <NotFoundPage />;
  return <>{children}</>;
}

/** Page chrome shared by every admin screen: toasts and the step-up password prompt. */
export function AdminPage({
  caps,
  children,
}: {
  caps: Capability[];
  children: ReactNode;
}) {
  return (
    <Gate caps={caps}>
      <ReauthProvider>{children}</ReauthProvider>
    </Gate>
  );
}

/** Plain-language message for a failed request. */
export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "audit_unavailable")
      return "This is temporarily unavailable. Try again in a moment.";
    if (e.code === "version_conflict")
      return "Someone else changed this while you were editing. Reload to see the latest version.";
    // Validation errors: say what to fix, not the bare status ("Bad Request"),
    // since a form may not show every field's error inline.
    const fields = [...new Set((e.problem?.errors ?? []).map((f) => f.message).filter(Boolean))];
    if (fields.length > 0) return fields.join(" ");
    return e.message;
  }
  return "Something went wrong. Check your connection and try again.";
}

export const isStatus = (e: unknown, status: number) =>
  e instanceof ApiError && e.status === status;
export const fieldErrors = (e: unknown): Record<string, string> => {
  const out: Record<string, string> = {};
  if (e instanceof ApiError)
    for (const f of e.problem?.errors ?? []) out[f.field] = f.message;
  return out;
};

/** Inline form-level error. */
export function FormError({ error }: { error: unknown }) {
  if (!error) return null;
  return <Banner tone="danger">{errorMessage(error)}</Banner>;
}

// ---- step-up (reauth) -----------------------------------------------------------------------

type Runner = <T>(fn: () => Promise<T>) => Promise<T>;
const ReauthContext = createContext<Runner | null>(null);

/** Returns `withReauth(fn)`: runs fn and, on 403 reauth_required, asks for the password once and retries. */
export function useReauth(): Runner {
  const r = useContext(ReauthContext);
  if (!r) throw new Error("useReauth used outside <ReauthProvider>");
  return r;
}

export function ReauthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const pending = useRef<{
    resolve: () => void;
    reject: (e: unknown) => void;
  } | null>(null);

  const ask = useCallback(
    () =>
      new Promise<void>((resolve, reject) => {
        pending.current = { resolve, reject };
        setPassword("");
        setError(null);
        setOpen(true);
      }),
    [],
  );

  const run: Runner = useCallback(
    async (fn) => {
      try {
        return await fn();
      } catch (e) {
        if (
          e instanceof ApiError &&
          e.status === 403 &&
          e.code === "reauth_required"
        ) {
          await ask();
          return await fn();
        }
        throw e;
      }
    },
    [ask],
  );

  async function submit() {
    setBusy(true);
    setError(null);
    try {
      const info = unwrap(
        await client.POST("/auth/reauth", { body: { password } }),
      );
      setCsrfToken(info.csrf_token);
      qc.setQueryData(sessionQuery.queryKey, info);
      setOpen(false);
      setPassword("");
      pending.current?.resolve();
      pending.current = null;
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  function cancel() {
    setOpen(false);
    setPassword("");
    pending.current?.reject(
      new ApiError(
        403,
        "Password confirmation was cancelled.",
        "reauth_cancelled",
      ),
    );
    pending.current = null;
  }

  return (
    <ReauthContext.Provider value={run}>
      {children}
      <Dialog
        open={open}
        onClose={cancel}
        title="Confirm your password"
        footer={
          <>
            <Button onClick={cancel}>Cancel</Button>
            <Button
              variant="primary"
              disabled={busy || password === ""}
              onClick={submit}
            >
              {busy ? "Checking" : "Confirm"}
            </Button>
          </>
        }
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!busy && password) void submit();
          }}
        >
          <p className="help" style={{ marginBottom: "var(--space-3)" }}>
            This change needs your password again. You will not be asked again
            for a few minutes.
          </p>
          <PasswordField
            label="Your password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            error={error ? errorMessage(error) : undefined}
          />
        </form>
      </Dialog>
    </ReauthContext.Provider>
  );
}

// ---- formatting -----------------------------------------------------------------------------

export function formatBytes(n: number | null | undefined): string {
  if (n == null) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let v = n;
  let i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${i === 0 ? v : v >= 100 ? v.toFixed(0) : v.toFixed(v >= 10 ? 1 : 2)} ${units[i]}`;
}

const dateFmt = new Intl.DateTimeFormat("en-US", {
  month: "short",
  day: "numeric",
  year: "numeric",
});
const timeFmt = new Intl.DateTimeFormat("en-US", {
  hour: "numeric",
  minute: "2-digit",
});

export function formatDate(iso: string | null | undefined): string {
  return iso ? dateFmt.format(new Date(iso)) : "Never";
}

/** "Today, 9:14 AM", "Yesterday", or "Dec 2, 2026". */
export function formatWhen(
  iso: string | null | undefined,
  now = new Date(),
): string {
  if (!iso) return "Never";
  const d = new Date(iso);
  const days = Math.floor((startOfDay(now) - startOfDay(d)) / 86_400_000);
  if (days === 0) return `Today, ${timeFmt.format(d)}`;
  if (days === 1) return "Yesterday";
  return dateFmt.format(d);
}
const startOfDay = (d: Date) =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

export const plural = (n: number, one: string, many = `${one}s`) =>
  `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;

// ---- badges ---------------------------------------------------------------------------------

const STATUS: Record<
  string,
  { variant: BadgeVariant; icon: string; label: string }
> = {
  active: { variant: "success", icon: "circle-check", label: "Active" },
  invited: { variant: "warning", icon: "mail", label: "Invitation pending" },
  suspended: { variant: "danger", icon: "ban", label: "Suspended" },
  archived: { variant: "neutral", icon: "archive", label: "Archived" },
  deactivated: { variant: "neutral", icon: "ban", label: "Deactivated" },
  deleted: { variant: "neutral", icon: "trash-2", label: "Deleted" },
  expired: { variant: "neutral", icon: "clock", label: "Expired" },
  revoked: { variant: "neutral", icon: "ban", label: "Revoked" },
  locked: { variant: "warning", icon: "lock", label: "Locked" },
  disabled: { variant: "neutral", icon: "ban", label: "Disabled" },
};

/** State badge: colour is only ever used for state, and the label is always shown. */
export function StatusBadge({ status }: { status: string }) {
  const s = STATUS[status] ?? {
    variant: "neutral" as BadgeVariant,
    icon: "circle",
    label: status,
  };
  return (
    <Badge variant={s.variant} icon={s.icon}>
      {s.label}
    </Badge>
  );
}

export const PROFILE_LABEL: Record<string, string> = {
  full: "Full access",
  contributor: "Contributor",
  read_only: "Read only",
  upload_only: "Upload only",
  custom: "Custom",
};

export const PERMISSION_LABEL: Record<string, string> = {
  list: "View",
  download: "Download",
  upload: "Upload",
  overwrite: "Replace files",
  create_dirs: "Create folders",
  rename: "Rename",
  delete: "Delete",
  copy: "Copy",
  share: "Share",
};

/** Load more pagination helper: cursors collected in a stack so Newer/Older both work. */
export function useCursorPager() {
  const [stack, setStack] = useState<string[]>([]);
  const cursor = stack.length ? stack[stack.length - 1] : undefined;
  return {
    cursor,
    hasPrevious: stack.length > 0,
    next: (c: string) => setStack((s) => [...s, c]),
    previous: () => setStack((s) => s.slice(0, -1)),
    reset: () => setStack([]),
    page: stack.length + 1,
  };
}

export function useDebounced<T>(value: T, ms = 300): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = window.setTimeout(() => setV(value), ms);
    return () => window.clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** A storage quota typed in whole or fractional gigabytes. Empty means no quota; zero or less is not a quota. */
export function parseQuotaGb(text: string): { bytes: number | null; error?: string } {
  const t = text.trim();
  if (t === "") return { bytes: null };
  const n = Number(t);
  if (!Number.isFinite(n) || n <= 0)
    return {
      bytes: null,
      error: "Enter a quota greater than 0 GB, or leave it empty for no quota.",
    };
  return { bytes: Math.max(1, Math.round(n * 1e9)) };
}
