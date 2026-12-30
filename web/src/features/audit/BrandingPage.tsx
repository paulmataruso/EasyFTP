// SPDX-License-Identifier: AGPL-3.0-only

import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, client, unwrap } from "../../api/client";
import type { components } from "../../api/schema";
import { Icon } from "../../components/Icon";
import {
  Banner,
  Button,
  ConfirmDialog,
  Seg,
  Skeleton,
  TextField,
  useToast,
} from "../../components/ui";
import { can, useSession } from "../../session";
import { messageOf } from "../sharing/format";
import "./branding.css";
import { reloadBranding } from "../../branding";
import {
  checksFor,
  contrastRatio,
  DARK_CANVAS,
  LIGHT_CANVAS,
  normalizeHex,
  type Check,
} from "./contrast";
import { NotFoundPage } from "../../routes/NotFound";
import { ReauthDialog } from "./ReauthDialog";

type BrandingAdmin = components["schemas"]["BrandingAdmin"];
type Branding = components["schemas"]["Branding"];
type BrandTokens = components["schemas"]["BrandTokens"];
type Kind = components["schemas"]["BrandingAssetKind"];

interface Form {
  company_name: string;
  tagline: string;
  support_email: string;
  support_phone: string;
  email_footer: string;
  brand_color: string;
}

const KEY = ["admin", "branding"];

const SLOTS: {
  kind: Kind;
  title: string;
  help: string;
  theme: "light" | "dark";
  favicon?: boolean;
}[] = [
  {
    kind: "wordmark",
    title: "Header wordmark for light backgrounds",
    help: "Top left of the portal. SVG or PNG, wide shape. Without one, your logo or the EasyFTP wordmark is shown.",
    theme: "light",
  },
  {
    kind: "wordmark_dark",
    title: "Header wordmark for dark backgrounds",
    help: "Shown in dark theme.",
    theme: "dark",
  },
  {
    kind: "logo",
    title: "Logo for light backgrounds",
    help: "SVG or PNG, any proportions.",
    theme: "light",
  },
  {
    kind: "logo_dark",
    title: "Logo for dark backgrounds",
    help: "Shown in dark theme.",
    theme: "dark",
  },
  {
    kind: "favicon",
    title: "Favicon",
    help: "Square PNG or SVG, at least 64 by 64 px.",
    theme: "light",
    favicon: true,
  },
];

function formFrom(b: BrandingAdmin): Form {
  const src = b.draft ?? b.published;
  return {
    company_name: src.company_name ?? "",
    tagline: src.tagline ?? "",
    support_email: src.support_email ?? "",
    support_phone: src.support_phone ?? "",
    email_footer: (b.draft ? b.draft.email_footer : b.email_footer) ?? "",
    brand_color: src.brand_color ?? "",
  };
}

// An empty string clears an optional field; an absent one leaves it unchanged.
const nullable = (s: string) => s.trim();

export function BrandingPage() {
  const s = useSession();
  if (!can(s, "branding.manage")) return <NotFoundPage />;
  return <BrandingContent />;
}

// Unsaved edits survive an image upload: the form restarts from the new draft, then picks these back up.
let carriedEdits: Form | null = null;
function takeCarriedEdits(): Form | null {
  const f = carriedEdits;
  carriedEdits = null;
  return f;
}

function BrandingContent() {
  const q = useQuery({
    queryKey: KEY,
    queryFn: async () => unwrap(await client.GET("/admin/branding")),
    retry: false,
  });
  if (q.isPending)
    return (
      <div
        className="page page--wide"
        aria-busy="true"
        aria-label="Loading branding"
      >
        <Skeleton height={32} width={200} style={{ marginBottom: 24 }} />
        <Skeleton height={240} />
      </div>
    );
  if (q.isError)
    return (
      <div className="page page--wide">
        <Banner
          tone="danger"
          actions={
            <Button size="sm" onClick={() => void q.refetch()}>
              Try again
            </Button>
          }
        >
          Branding could not be loaded. {messageOf(q.error, "")}
        </Banner>
      </div>
    );
  // Re-key when the server copy changes so the form restarts from it (after save, discard or publish).
  return (
    <BrandingForm
      key={`${q.data.published.version}:${q.data.has_unpublished_changes}:${q.data.draft?.version ?? ""}`}
      data={q.data}
    />
  );
}

function BrandingForm({ data }: { data: BrandingAdmin }) {
  const qc = useQueryClient();
  const toast = useToast();
  const initial = formFrom(data);
  const [form, setForm] = useState<Form>(() => takeCarriedEdits() ?? initial);
  const [show, setShow] = useState<"both" | "light" | "dark">("both");
  const [confirm, setConfirm] = useState<null | "discard" | "publish">(null);
  const [reauth, setReauth] = useState<(() => void) | null>(null);
  const set = (p: Partial<Form>) => setForm((f) => ({ ...f, ...p }));

  const dirty = (Object.keys(initial) as (keyof Form)[]).some(
    (k) => initial[k] !== form[k],
  );
  const hex = normalizeHex(form.brand_color);
  const hexBad = form.brand_color.trim() !== "" && !hex;

  // Tokens for the live preview come from the server derivation of the colour typed so far (nothing is saved).
  const [debounced, setDebounced] = useState(hex);
  useEffect(() => {
    const t = window.setTimeout(() => setDebounced(hex), 350);
    return () => window.clearTimeout(t);
  }, [hex]);
  const preview = useQuery({
    queryKey: ["admin", "branding", "preview", debounced],
    enabled: !!debounced,
    retry: false,
    queryFn: async () =>
      unwrap(
        await client.POST("/admin/branding/preview", {
          body: { brand_color: debounced! },
        }),
      ),
  });
  const current: Branding = data.draft ?? data.published;
  const tokens =
    preview.data?.tokens ??
    (hex === normalizeHex(current.brand_color) ? current.tokens : undefined);
  const adjustments =
    preview.data?.adjustments ?? data.draft?.adjustments ?? [];

  const onReauth = (retry: () => void) => (e: unknown) => {
    if (
      e instanceof ApiError &&
      e.status === 403 &&
      e.code === "reauth_required"
    )
      setReauth(() => retry);
  };

  const saveBody = () => ({
    company_name: form.company_name.trim(),
    tagline: nullable(form.tagline),
    support_email: nullable(form.support_email),
    support_phone: nullable(form.support_phone),
    email_footer: nullable(form.email_footer),
    brand_color: hex ?? current.brand_color,
  });
  const save = useMutation({
    mutationFn: async () =>
      unwrap(await client.PUT("/admin/branding/draft", { body: saveBody() })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY });
      toast.show({ message: "Draft saved" });
    },
    onError: onReauth(() => save.mutate()),
  });
  const publish = useMutation({
    mutationFn: async () => {
      if (dirty)
        unwrap(await client.PUT("/admin/branding/draft", { body: saveBody() }));
      return unwrap(await client.POST("/admin/branding/publish"));
    },
    onSuccess: (res) => {
      qc.setQueryData(KEY, res);
      // The running app reads branding from a module store, not the query cache.
      void reloadBranding();
      setConfirm(null);
      toast.show({ message: "Branding published" });
    },
    onError: onReauth(() => publish.mutate()),
  });
  const discard = useMutation({
    mutationFn: async () => {
      const res = await client.DELETE("/admin/branding/draft");
      if (!res.response.ok) unwrap(res as never);
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY });
      setConfirm(null);
      toast.show({ message: "Draft discarded" });
    },
  });

  const emailBad =
    form.support_email.trim() !== "" &&
    !/^\S+@\S+\.\S+$/.test(form.support_email.trim());
  const nameMissing = form.company_name.trim() === "";
  const invalid = hexBad || emailBad || nameMissing;
  const busy = save.isPending || publish.isPending || discard.isPending;
  const hasDraftOrEdits = dirty || data.has_unpublished_changes;

  const lightChecks: Check[] = tokens ? checksFor("light", tokens.light) : [];
  const darkChecks: Check[] = tokens ? checksFor("dark", tokens.dark) : [];

  // The image uploaded into this slot (the draft once there is one, else what is live).
  const ownImage = (kind: Kind): string | null => {
    // Draft URLs carry a content hash, so a replaced image is fetched again.
    return (data.draft ?? data.published)[`${kind}_url`] ?? null;
  };
  // What a sign-in or favicon slot shows: a missing dark logo falls back to the light one.
  const logoFor = (kind: Kind, theme: "light" | "dark"): string | null =>
    ownImage(kind) ?? (theme === "dark" ? ownImage("logo") : null);
  // What the portal header shows, mirroring the fallback order in branding.ts.
  const headerFor = (theme: "light" | "dark"): string =>
    theme === "light"
      ? (ownImage("wordmark") ?? ownImage("logo") ?? "/wordmark.svg")
      : (ownImage("wordmark_dark") ??
        ownImage("wordmark") ??
        ownImage("logo_dark") ??
        ownImage("logo") ??
        "/wordmark-dark.svg");

  return (
    <>
      <div
        className="page page--wide"
        style={{ paddingBottom: "var(--space-6)" }}
      >
        <div className="page-title">
          <div>
            <h1>Branding</h1>
            <p>
              How the portal looks to your clients, in the browser and in email.
            </p>
          </div>
        </div>
        {data.has_unpublished_changes && !dirty && (
          <Banner tone="info">
            You have a saved draft. It is not live until you publish it.
          </Banner>
        )}
        <div className="brand-layout">
          <form
            className="brand-form"
            aria-label="Branding settings"
            onSubmit={(e) => e.preventDefault()}
          >
            <section className="group" aria-labelledby="id-h">
              <h2 id="id-h">Identity</h2>
              <TextField
                label="Company name"
                value={form.company_name}
                error={nameMissing ? "Enter a company name." : undefined}
                onChange={(e) => set({ company_name: e.target.value })}
              />
            </section>

            <section className="group" aria-labelledby="lg-h">
              <h2 id="lg-h">Wordmark, logo and favicon</h2>
              {SLOTS.map((slot) => (
                <LogoSlot
                  key={slot.kind}
                  slot={slot}
                  src={
                    slot.kind === "wordmark" || slot.kind === "wordmark_dark"
                      ? headerFor(slot.theme)
                      : logoFor(slot.kind, slot.theme)
                  }
                  hasImage={!!ownImage(slot.kind)}
                  onChanged={() => {
                    carriedEdits = form;
                    void qc.invalidateQueries({ queryKey: KEY });
                  }}
                  onReauth={onReauth}
                />
              ))}
            </section>

            <section className="group" aria-labelledby="co-h">
              <h2 id="co-h">Brand colour</h2>
              <div className="field">
                <label htmlFor="hex">Colour</label>
                <div className="color-field">
                  <span
                    className="swatch"
                    aria-hidden="true"
                    style={{ background: hex ?? "transparent" }}
                  />
                  <input
                    id="hex"
                    className="input mono"
                    style={{ width: 140 }}
                    value={form.brand_color}
                    aria-invalid={hexBad || undefined}
                    aria-describedby="hex-help"
                    onChange={(e) => set({ brand_color: e.target.value })}
                  />
                  <span
                    className="help"
                    id="hex-help"
                    style={hexBad ? { color: "var(--danger-fg)" } : undefined}
                  >
                    {hexBad
                      ? "Enter a six-digit hex code, like #E8590C."
                      : "Enter a hex code."}
                  </span>
                </div>
              </div>
              <div role="group" aria-labelledby="how-h">
                <div
                  className="label"
                  id="how-h"
                  style={{ marginBottom: "var(--space-2)" }}
                >
                  How your colour is used
                </div>
                {hex && <RawChecks hex={hex} />}
                {tokens ? (
                  <>
                    <ChecksList title="Light theme" checks={lightChecks} />
                    <ChecksList title="Dark theme" checks={darkChecks} />
                  </>
                ) : preview.isError ? (
                  <Banner tone="warning">
                    The colour preview is unavailable. The checks above still
                    apply.
                  </Banner>
                ) : null}
              </div>
              {adjustments.length > 0 && (
                <Banner tone="info">
                  {adjustments.map((a) => (
                    <span key={a.token} style={{ display: "block" }}>
                      {a.message}
                    </span>
                  ))}
                </Banner>
              )}
            </section>

            <section className="group" aria-labelledby="sp-h">
              <h2 id="sp-h">Sign-in page and email</h2>
              <TextField
                label="Sign-in page tagline"
                value={form.tagline}
                onChange={(e) => set({ tagline: e.target.value })}
              />
              <div className="two">
                <TextField
                  label="Support email"
                  type="email"
                  value={form.support_email}
                  error={emailBad ? "Enter a valid email address." : undefined}
                  onChange={(e) => set({ support_email: e.target.value })}
                />
                <TextField
                  label="Support phone"
                  type="tel"
                  value={form.support_phone}
                  onChange={(e) => set({ support_phone: e.target.value })}
                />
              </div>
              <div className="field">
                <label htmlFor="ft">Email footer text</label>
                <textarea
                  id="ft"
                  className="textarea"
                  rows={3}
                  value={form.email_footer}
                  onChange={(e) => set({ email_footer: e.target.value })}
                />
              </div>
            </section>
          </form>

          <aside className="preview-col" aria-label="Preview">
            <div className="preview-head">
              <h2>Preview</h2>
              <Seg
                label="Theme shown"
                value={show}
                onChange={setShow}
                options={[
                  { value: "both", label: "Both" },
                  { value: "light", label: "Light" },
                  { value: "dark", label: "Dark" },
                ]}
              />
            </div>
            {(["light", "dark"] as const).map(
              (theme) =>
                (show === "both" || show === theme) && (
                  <PreviewFrame
                    key={theme}
                    theme={theme}
                    tokens={tokens?.[theme]}
                    form={form}
                    logo={logoFor(
                      theme === "light" ? "logo" : "logo_dark",
                      theme,
                    )}
                    header={headerFor(theme)}
                  />
                ),
            )}
            <p className="help">
              Scaled down. Your changes show here before they go live.
            </p>
          </aside>
        </div>
      </div>
      <div className="savebar">
        <span className="savebar__text" role="status">
          <Icon name="scroll-text" />
          {save.isError || publish.isError || discard.isError
            ? messageOf(
                save.error ?? publish.error ?? discard.error,
                "That did not work. Try again.",
              )
            : "Publishing changes the portal for everyone immediately. It's recorded in the audit log."}
        </span>
        <Button
          disabled={busy || !data.has_unpublished_changes}
          onClick={() => setConfirm("discard")}
        >
          Discard draft
        </Button>
        <Button
          disabled={busy || !dirty || invalid}
          onClick={() => save.mutate()}
        >
          {save.isPending ? "Saving" : "Save draft"}
        </Button>
        <Button
          variant="primary"
          disabled={busy || invalid || !hasDraftOrEdits}
          onClick={() => setConfirm("publish")}
        >
          {publish.isPending ? "Publishing" : "Publish"}
        </Button>
      </div>

      <ConfirmDialog
        open={confirm === "publish"}
        onClose={() => setConfirm(null)}
        onConfirm={() => publish.mutate()}
        title="Publish branding?"
        confirmLabel={publish.isPending ? "Publishing" : "Publish"}
      >
        This changes the sign-in page, the portal and email for everyone
        straight away.
      </ConfirmDialog>
      <ConfirmDialog
        open={confirm === "discard"}
        onClose={() => setConfirm(null)}
        onConfirm={() => discard.mutate()}
        title="Discard the draft?"
        confirmLabel={discard.isPending ? "Discarding" : "Discard draft"}
        destructive
      >
        Your unpublished changes and uploaded images will be lost. The live
        branding stays as it is.
      </ConfirmDialog>
      <ReauthDialog
        open={reauth != null}
        onClose={() => setReauth(null)}
        onDone={() => {
          const again = reauth;
          setReauth(null);
          again?.();
        }}
      />
    </>
  );
}

function RawChecks({ hex }: { hex: string }) {
  const onWhite = contrastRatio(hex, LIGHT_CANVAS);
  const onDark = contrastRatio(hex, DARK_CANVAS);
  const row = (label: string, r: number) => (
    <span className="help" style={{ display: "block" }}>
      {label} <span className="num">{r.toFixed(1)}:1</span>{" "}
      {r >= 4.5
        ? "(passes AA)"
        : "(too low for text; buttons and links use a deeper or lighter shade)"}
    </span>
  );
  return (
    <div style={{ marginBottom: "var(--space-2)" }}>
      {row("Your colour on white", onWhite)}
      {row("Your colour on the dark background", onDark)}
    </div>
  );
}

function ChecksList({ title, checks }: { title: string; checks: Check[] }) {
  return (
    <div style={{ marginBottom: "var(--space-3)" }}>
      <div className="help" style={{ marginBottom: "var(--space-1)" }}>
        {title}
      </div>
      <div className="tones">
        {checks.map((c) => (
          <div className="tone" key={c.id}>
            <span
              className="swatch swatch--sm"
              aria-hidden="true"
              style={{ background: c.swatchHex }}
            />
            <div>
              <b>{c.title}</b>
              <span className="hex mono">{c.swatchHex}</span>
              <span className="use">{c.use}</span>
            </div>
            <div className="result">
              <Icon
                name={c.level === "fail" ? "circle-alert" : "circle-check"}
              />
              {c.pair} <span className="num">{c.ratio.toFixed(1)}:1</span> ·{" "}
              {c.level === "fail" ? "fails AA" : `passes ${c.level}`}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function LogoSlot({
  slot,
  src,
  hasImage,
  onChanged,
  onReauth,
}: {
  slot: (typeof SLOTS)[number];
  src: string | null;
  hasImage: boolean;
  onChanged: () => void;
  onReauth: (retry: () => void) => (e: unknown) => void;
}) {
  const toast = useToast();
  const input = useRef<HTMLInputElement>(null);
  const [fileError, setFileError] = useState<string | null>(null);
  const upload = useMutation({
    mutationFn: async (file: File) => {
      const fd = new FormData();
      fd.append("file", file);
      return unwrap(
        await client.PUT("/admin/branding/assets/{kind}", {
          params: { path: { kind: slot.kind } },
          body: { file: "" },
          bodySerializer: () => fd,
        }),
      );
    },
    onSuccess: () => {
      onChanged();
      toast.show({ message: `${slot.title} updated` });
    },
    onError: (e, file) => onReauth(() => upload.mutate(file))(e),
  });
  const remove = useMutation({
    mutationFn: async () => {
      const res = await client.DELETE("/admin/branding/assets/{kind}", {
        params: { path: { kind: slot.kind } },
      });
      if (!res.response.ok) unwrap(res as never);
    },
    onSuccess: () => {
      onChanged();
      toast.show({ message: `${slot.title} removed` });
    },
  });
  function pick(file: File | undefined) {
    if (input.current) input.current.value = "";
    if (!file) return;
    if (
      !/^image\/(png|svg\+xml)$/.test(file.type) &&
      !/\.(png|svg)$/i.test(file.name)
    ) {
      setFileError("Use an SVG or PNG file.");
      return;
    }
    setFileError(null);
    upload.mutate(file);
  }
  const err =
    fileError ??
    (upload.isError &&
    !(
      upload.error instanceof ApiError &&
      upload.error.code === "reauth_required"
    )
      ? messageOf(upload.error)
      : remove.isError
        ? messageOf(remove.error)
        : null);
  return (
    <div>
      <div className={`logo-slot${slot.favicon ? " logo-slot--favicon" : ""}`}>
        <div
          className="logo-slot__img"
          data-theme={slot.theme}
          style={{ background: "var(--bg-canvas)" }}
        >
          {src ? (
            <img
              src={src}
              alt={slot.favicon ? "" : `Current ${slot.title.toLowerCase()}`}
              {...(slot.favicon ? { width: 32, height: 32 } : {})}
            />
          ) : (
            <span className="muted">None</span>
          )}
        </div>
        <div className="logo-slot__text">
          <b>{slot.title}</b>
          <span>{slot.help}</span>
        </div>
        <div className="logo-slot__actions">
          <input
            ref={input}
            type="file"
            accept="image/png,image/svg+xml,.png,.svg"
            className="visually-hidden"
            aria-label={`${slot.title} file`}
            tabIndex={-1}
            onChange={(e) => pick(e.target.files?.[0])}
          />
          <Button
            size="sm"
            icon="upload"
            disabled={upload.isPending}
            onClick={() => input.current?.click()}
            aria-label={`${hasImage ? "Replace" : "Upload"} ${slot.title}`}
          >
            {upload.isPending ? "Uploading" : hasImage ? "Replace" : "Upload"}
          </Button>
          {hasImage && (
            <Button
              size="sm"
              variant="ghost"
              disabled={remove.isPending}
              onClick={() => remove.mutate()}
              aria-label={`Remove ${slot.title}`}
            >
              Remove
            </Button>
          )}
        </div>
      </div>
      {err && (
        <p
          className="error-text"
          role="alert"
          style={{ margin: "var(--space-1) 0 0" }}
        >
          {err}
        </p>
      )}
    </div>
  );
}

function PreviewFrame({
  theme,
  tokens,
  form,
  logo,
  header,
}: {
  theme: "light" | "dark";
  tokens?: BrandTokens;
  form: Form;
  logo: string | null;
  header: string;
}) {
  const sfx = theme === "dark" ? "-dark" : "";
  const style = tokens
    ? ({
        background: "var(--bg-canvas)",
        color: "var(--text)",
        [`--brand-bg${sfx}`]: tokens.action_bg,
        [`--brand-bg-hover${sfx}`]: tokens.action_bg,
        [`--brand-on${sfx}`]: tokens.action_fg,
        [`--brand-fg${sfx}`]: tokens.link,
        [`--brand-subtle${sfx}`]: tokens.selection_bg,
        [`--brand-subtle-hover${sfx}`]: tokens.selection_bg,
      } as React.CSSProperties)
    : { background: "var(--bg-canvas)", color: "var(--text)" };
  const name = form.company_name || "Your company";
  return (
    <div
      className="preview-frame"
      data-theme={theme}
      style={{ background: "var(--bg-canvas)" }}
    >
      <div className="preview-frame__label">
        <Icon name={theme === "light" ? "sun" : "moon"} />
        {theme === "light" ? "Light theme" : "Dark theme"}
      </div>
      <div
        className="preview-stack"
        style={style}
        role="img"
        aria-label={`Preview of the sign-in page and portal in the ${theme} theme`}
      >
        <div className="brand-login">
          {logo ? <img src={logo} alt="" /> : <b>{name}</b>}
          <div className="field-mock" />
          <div className="field-mock" />
          <div className="btn-mock">Sign in</div>
          <span className="link-mock">Forgot your password?</span>
        </div>
        <div className="mini">
          <div className="mini__side">
            <div className="mini__brand">
              <img src={header} alt="" />
            </div>
            <div className="mini__new">
              <Icon name="plus" />
              New
            </div>
            <div className="mini__nav">
              <Icon name="house" />
              Home
            </div>
            <div className="mini__nav">
              <Icon name="clock" />
              Recent
            </div>
            <div className="mini__nav is-active">
              <Icon name="building-2" />
              Riverside Clinic
            </div>
            <div className="mini__nav">
              <Icon name="trash-2" />
              Trash
            </div>
          </div>
          <div className="mini__main">
            <div className="mini__top">
              <span className="mini__search">Search in all your projects</span>
              <span className="mini__avatar">JP</span>
            </div>
            <div className="mini__crumb">Riverside Clinic Expansion</div>
            <div className="mini__row head">
              <span>Name</span>
              <span>Modified</span>
              <span style={{ textAlign: "right" }}>Size</span>
            </div>
            <div className="mini__row is-selected">
              <span className="nm">
                <Icon name="file-text" />
                A-101 Ground Floor Plan.pdf
              </span>
              <span>Dec 4</span>
              <span className="num" style={{ textAlign: "right" }}>
                18.4 MB
              </span>
            </div>
            <div className="mini__row">
              <span className="nm">
                <Icon name="file-text" />
                A-102 Level 2 Floor Plan.pdf
              </span>
              <span>Dec 4</span>
              <span className="num" style={{ textAlign: "right" }}>
                17.9 MB
              </span>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
