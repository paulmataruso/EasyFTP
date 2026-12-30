// SPDX-License-Identifier: AGPL-3.0-only

import { PANES } from "../../components/panes";
import { ResizablePane } from "../../components/ResizablePane";
import { useEffect, useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, client, unwrap } from "../../api/client";
import { Icon } from "../../components/Icon";
import {
  Badge,
  Banner,
  Button,
  ChannelTag,
  Chip,
  Dialog,
  DetailsPanel,
  DropdownMenu,
  EmptyState,
  FilterChip,
  IconButton,
  KeyValue,
  Pager,
  Skeleton,
  TextField,
  useToast,
  type BadgeVariant,
  type Channel,
  type MenuEntry,
} from "../../components/ui";
import { can, useSession } from "../../session";
import { messageOf, formatDateTime } from "../sharing/format";
import "./audit.css";
import {
  fetchEvents,
  toFilter,
  hasNonDateFilter,
  type AuditStatus,
  type AuditEventDetail,
  type AuditEventSummary,
  type Filters,
  type Outcome,
} from "./api";
import {
  breakable,
  CHANNEL_LABEL,
  EVENT_LABEL,
  dayOf,
  fullLocal,
  shortHash,
  timeOf,
  utcStamp,
} from "./format";
import { ReauthDialog } from "./ReauthDialog";

const HOUR = 3_600_000;
const RANGES: { id: string; label: string; ms: number }[] = [
  { id: "1h", label: "Last hour", ms: HOUR },
  { id: "24h", label: "Last 24 hours", ms: 24 * HOUR },
  { id: "7d", label: "Last 7 days", ms: 7 * 24 * HOUR },
  { id: "30d", label: "Last 30 days", ms: 30 * 24 * HOUR },
];
const OUTCOMES: { value: Outcome; label: string }[] = [
  { value: "success", label: "Success" },
  { value: "failure", label: "Failed" },
  { value: "denied", label: "Denied" },
  { value: "partial", label: "Partial" },
];
const SOURCES = ["web", "sftp", "ftps", "ftp", "webdav", "share", "system"];

const rangeFilters = (
  r: (typeof RANGES)[number],
): Pick<Filters, "rangeLabel" | "from" | "to"> => ({
  rangeLabel: r.label,
  from: new Date(Date.now() - r.ms).toISOString(),
  to: undefined,
});

const OUTCOME_BADGE: Record<string, { variant: BadgeVariant; label: string }> =
  {
    success: { variant: "success", label: "Success" },
    failure: { variant: "danger", label: "Failed" },
    denied: { variant: "danger", label: "Denied" },
    partial: { variant: "warning", label: "Partial" },
    unknown: { variant: "neutral", label: "Unknown" },
  };

/** Who did it, in words. Anonymous visitors of a share link arrive as "share:<id>"; that id means nothing to a reader. */
export function actorName(a: AuditEventSummary["actor"]): string {
  const shown = a.display_name && !/^share:/i.test(a.display_name) ? a.display_name : "";
  if (shown) return shown;
  const raw = a.username || "";
  if (a.type === "share_link" || /^share:/i.test(raw))
    return "Share link visitor";
  if (raw) return raw;
  return a.type === "system" ? "System" : "Anonymous";
}

export function AuditPage() {
  const s = useSession();
  const canView = can(s, "audit.view");
  if (!canView) return null;
  return (
    <AuditContent
      canVerify={can(s, "audit.verify")}
      canExport={can(s, "audit.export")}
    />
  );
}

function AuditContent({
  canVerify,
  canExport,
}: {
  canVerify: boolean;
  canExport: boolean;
}) {
  const toast = useToast();
  const qc = useQueryClient();
  const [filters, setFilters] = useState<Filters>(() =>
    rangeFilters(RANGES[1]!),
  );
  const [cursors, setCursors] = useState<(string | undefined)[]>([undefined]);
  const [selected, setSelected] = useState<string | null>(null);
  const [customOpen, setCustomOpen] = useState(false);
  const [reauth, setReauth] = useState<(() => void) | null>(null);

  const cursor = cursors[cursors.length - 1];
  const patch = (p: Partial<Filters>) => {
    setFilters((f) => ({ ...f, ...p }));
    setCursors([undefined]);
    setSelected(null);
  };

  const events = useQuery({
    queryKey: ["audit", "events", filters, cursor],
    queryFn: () => fetchEvents(filters, cursor),
    retry: false,
  });
  const types = useQuery({
    queryKey: ["audit", "event-types"],
    queryFn: async () => unwrap(await client.GET("/admin/audit/event-types")),
    staleTime: 600_000,
  });
  // Audit-only staff may not list clients or projects: no request, no filter.
  const session = useSession();
  const clients = useQuery({
    queryKey: ["audit", "filter-clients"],
    enabled: can(session, "clients.view"),
    queryFn: async () =>
      unwrap(
        await client.GET("/admin/clients", {
          params: { query: { limit: 200 } },
        }),
      ),
    staleTime: 300_000,
    retry: false,
  });
  const projects = useQuery({
    queryKey: ["audit", "filter-projects"],
    enabled: can(session, "projects.view_all"),
    queryFn: async () =>
      unwrap(
        await client.GET("/admin/projects", {
          params: { query: { limit: 200 } },
        }),
      ),
    staleTime: 300_000,
    retry: false,
  });
  const typeLabel = useMemo(
    () =>
      new Map(
        (types.data?.items ?? []).map((t) => [
          t.event_type,
          EVENT_LABEL[t.event_type] ?? (t.description || t.event_type),
        ]),
      ),
    [types.data],
  );

  // Free-text and person boxes apply after a short pause.
  const [text, setText] = useState("");
  const [person, setPerson] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => {
      const q = text.trim() || undefined;
      const username = person.trim() || undefined;
      setFilters((f) =>
        f.q === q && f.username === username ? f : { ...f, q, username },
      );
      setCursors([undefined]);
    }, 350);
    return () => window.clearTimeout(t);
  }, [text, person]);

  const rangeOptions: MenuEntry[] = [
    ...RANGES.map((r) => ({
      id: r.id,
      label: r.label,
      onSelect: () => patch(rangeFilters(r)),
    })),
    {
      id: "custom",
      label: "Custom range…",
      onSelect: () => setCustomOpen(true),
    },
  ];
  const clientOptions: MenuEntry[] = [
    {
      id: "any",
      label: "Any client",
      onSelect: () => patch({ clientId: undefined, clientName: undefined }),
    },
    ...(clients.data?.items ?? []).map((c) => ({
      id: c.id,
      label: c.name,
      onSelect: () => patch({ clientId: c.id, clientName: c.name }),
    })),
  ];
  const projectOptions: MenuEntry[] = [
    {
      id: "any",
      label: "Any project",
      onSelect: () => patch({ projectId: undefined, projectName: undefined }),
    },
    ...(projects.data?.items ?? []).map((p) => ({
      id: p.id,
      label: p.name,
      onSelect: () => patch({ projectId: p.id, projectName: p.name }),
    })),
  ];
  const typeOptions: MenuEntry[] = [
    {
      id: "any",
      label: "Any event",
      onSelect: () => patch({ eventType: undefined }),
    },
    ...(types.data?.items ?? []).map((t) => ({
      id: t.event_type,
      label: EVENT_LABEL[t.event_type] ?? (t.description || t.event_type),
      onSelect: () => patch({ eventType: t.event_type }),
    })),
  ];
  const channelOptions: MenuEntry[] = [
    {
      id: "any",
      label: "Any channel",
      onSelect: () => patch({ source: undefined }),
    },
    ...SOURCES.map((v) => ({
      id: v,
      label: CHANNEL_LABEL[v] ?? v,
      onSelect: () => patch({ source: v }),
    })),
  ];
  const outcomeOptions: MenuEntry[] = [
    {
      id: "any",
      label: "Any outcome",
      onSelect: () => patch({ outcome: undefined }),
    },
    ...OUTCOMES.map((o) => ({
      id: o.value,
      label: o.label,
      onSelect: () => patch({ outcome: o.value }),
    })),
  ];

  // Verify now
  const [runId, setRunId] = useState<string | null>(null);
  const status = useQuery({
    queryKey: ["audit", "status"],
    queryFn: async () => unwrap(await client.GET("/admin/audit/status")),
    refetchInterval: 30_000,
    retry: false,
  });
  const run = useQuery({
    queryKey: ["audit", "run", runId],
    enabled: runId != null,
    queryFn: async () =>
      unwrap(
        await client.GET("/admin/audit/verification-runs/{run_id}", {
          params: { path: { run_id: runId! } },
        }),
      ),
    refetchInterval: (q) =>
      q.state.data && q.state.data.result !== "running" ? false : 1500,
  });
  const verify = useMutation({
    mutationFn: async () =>
      unwrap(
        await client.POST("/admin/audit/verification-runs", {
          body: { full: false },
        }),
      ),
    onSuccess: (r) => setRunId(r.id),
    onError: (e) => {
      if (
        e instanceof ApiError &&
        e.status === 403 &&
        e.code === "reauth_required"
      )
        setReauth(() => () => verify.mutate());
    },
  });
  const verifying =
    verify.isPending ||
    (runId != null && (!run.data || run.data.result === "running"));
  const finished = run.data?.result;
  const lastRun =
    finished && finished !== "running"
      ? { result: finished, firstBad: run.data?.first_bad_seq ?? null }
      : null;
  useEffect(() => {
    if (!runId || !finished || finished === "running") return;
    void qc.invalidateQueries({ queryKey: ["audit", "status"] });
    if (finished === "ok") toast.show({ message: "Audit chain verified" });
    // Run once per finished run.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [runId, finished]);

  // Export
  const exp = useMutation({
    mutationFn: async (format: "csv" | "jsonl" | "bundle") => {
      const res = await client.POST("/admin/audit/export", {
        body: { format, filter: toFilter(filters) },
        parseAs: "blob",
      });
      const blob = unwrap(res) as unknown as Blob;
      const name =
        /filename="?([^";]+)"?/.exec(
          res.response.headers.get("Content-Disposition") ?? "",
        )?.[1] ?? `audit.${format === "bundle" ? "zip" : format}`;
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = name;
      a.click();
      URL.revokeObjectURL(a.href);
      return name;
    },
    onSuccess: (name) => toast.show({ message: `Exported ${name}` }),
    onError: (e, format) => {
      if (
        e instanceof ApiError &&
        e.status === 403 &&
        e.code === "reauth_required"
      )
        setReauth(() => () => exp.mutate(format));
    },
  });

  const bundleBlocked = hasNonDateFilter(filters);
  const page = events.data;
  const rows = page?.items ?? [];
  const start = (cursors.length - 1) * 50 + 1;
  const total = page?.total_estimate;
  const unavailable =
    events.error instanceof ApiError &&
    events.error.code === "audit_unavailable";

  return (
    <div className="workspace">
      <section
        className="content pane-center"
        aria-label="Audit log"
        style={{ minWidth: 0 }}
      >
        <div className="page-head" style={{ paddingBottom: "var(--space-1)" }}>
          <h1>Audit log</h1>
          <div className="page-head__actions">
            {canVerify && (
              <Button
                size="sm"
                icon="shield-check"
                disabled={verifying}
                onClick={() => verify.mutate()}
              >
                {verifying ? "Verifying" : "Verify now"}
              </Button>
            )}
            {canExport && (
              <DropdownMenu
                label="Export"
                align="end"
                items={[
                  {
                    id: "csv",
                    label: "CSV",
                    onSelect: () => exp.mutate("csv"),
                  },
                  {
                    id: "jsonl",
                    label: "JSON lines",
                    onSelect: () => exp.mutate("jsonl"),
                  },
                  {
                    id: "bundle",
                    label: "Verifiable bundle (.zip)",
                    disabled: bundleBlocked,
                    onSelect: () => exp.mutate("bundle"),
                  },
                  ...(bundleBlocked
                    ? [
                        {
                          type: "label" as const,
                          label:
                            "A bundle always covers the whole date range. Clear the other filters to export one.",
                        },
                      ]
                    : []),
                ]}
                trigger={(p) => (
                  <Button
                    size="sm"
                    icon="download"
                    iconEnd="chevron-down"
                    disabled={exp.isPending}
                    {...p}
                  >
                    {exp.isPending ? "Exporting" : "Export"}
                  </Button>
                )}
              />
            )}
          </div>
        </div>

        <IntegrityBar
          status={status.data}
          loading={status.isPending}
          failed={status.isError}
          lastRun={lastRun}
          verifying={verifying}
        />
        {exp.isError &&
          !(
            exp.error instanceof ApiError &&
            exp.error.code === "reauth_required"
          ) && (
            <div className="audit-banner">
              <Banner tone="danger">
                The export failed. {messageOf(exp.error, "")}
              </Banner>
            </div>
          )}
        {verify.isError &&
          !(
            verify.error instanceof ApiError &&
            verify.error.code === "reauth_required"
          ) && (
            <div className="audit-banner">
              <Banner tone="danger">
                {verify.error instanceof ApiError &&
                verify.error.code === "verification_running"
                  ? "A verification is already running."
                  : messageOf(verify.error, "Verification could not start.")}
              </Banner>
            </div>
          )}

        <div className="audit-filters" role="group" aria-label="Filters">
          <FilterChip
            label="Date"
            value={filters.rangeLabel}
            options={rangeOptions}
          />
          <label className="search-inline">
            <Icon name="user" size="sm" />
            <input
              type="search"
              placeholder="Person"
              aria-label="Filter by person"
              value={person}
              onChange={(e) => setPerson(e.target.value)}
            />
          </label>
          {clients.data && (
            <FilterChip
              label="Client"
              value={filters.clientName}
              options={clientOptions}
            />
          )}
          {projects.data && (
            <FilterChip
              label="Project"
              value={filters.projectName}
              options={projectOptions}
            />
          )}
          <FilterChip
            label="Event type"
            value={
              filters.eventType
                ? (typeLabel.get(filters.eventType) ?? filters.eventType)
                : undefined
            }
            options={typeOptions}
          />
          <FilterChip
            label="Channel"
            value={
              filters.source
                ? (CHANNEL_LABEL[filters.source] ?? filters.source)
                : undefined
            }
            options={channelOptions}
          />
          <FilterChip
            label="Outcome"
            value={OUTCOMES.find((o) => o.value === filters.outcome)?.label}
            options={outcomeOptions}
          />
          {filters.sessionRef && (
            <Chip
              on
              onClick={() => patch({ sessionRef: undefined })}
              icon="x"
              value={filters.sessionRef}
            >
              Session
            </Chip>
          )}
          {filters.transferId && (
            <Chip
              on
              onClick={() => patch({ transferId: undefined })}
              icon="x"
              value={filters.transferId.slice(0, 8)}
            >
              Transfer
            </Chip>
          )}
          {filters.correlationId && (
            <Chip
              on
              onClick={() => patch({ correlationId: undefined })}
              icon="x"
              value={filters.correlationId.slice(0, 8)}
            >
              Request
            </Chip>
          )}
          <label className="search-inline">
            <Icon name="search" size="sm" />
            <input
              type="search"
              placeholder="Search file name or path"
              aria-label="Search audit log"
              value={text}
              onChange={(e) => setText(e.target.value)}
            />
          </label>
        </div>

        <div
          className="table-wrap"
          style={{ padding: "0 var(--space-2) var(--space-6)" }}
        >
          {events.isPending ? (
            <div
              aria-busy="true"
              aria-label="Loading events"
              style={{ padding: "var(--space-3)" }}
            >
              {[0, 1, 2, 3, 4, 5].map((i) => (
                <Skeleton key={i} height={24} style={{ marginBottom: 12 }} />
              ))}
            </div>
          ) : events.isError ? (
            <div className="audit-empty">
              <Banner
                tone="danger"
                actions={
                  <Button size="sm" onClick={() => void events.refetch()}>
                    Try again
                  </Button>
                }
              >
                {unavailable
                  ? "The audit log is temporarily unavailable. Try again in a moment."
                  : `Events could not be loaded. ${messageOf(events.error, "")}`}
              </Banner>
            </div>
          ) : rows.length === 0 ? (
            <EmptyState icon="scroll-text" title="No events match">
              Try a wider date range or remove a filter.
            </EmptyState>
          ) : (
            <>
              <table
                className="table table--compact table--audit"
                aria-label="Audit events"
              >
                <thead>
                  <tr>
                    <th style={{ width: 92 }}>Time</th>
                    <th style={{ width: 112 }}>Actor</th>
                    <th style={{ width: 160 }}>Event</th>
                    <th>Target</th>
                    <th style={{ width: 96 }}>Channel</th>
                    <th style={{ width: 104 }} className="col-ip">
                      IP
                    </th>
                    <th style={{ width: 96 }}>Outcome</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((e) => (
                    <EventRow
                      key={e.id}
                      e={e}
                      label={typeLabel.get(e.event_type)}
                      selected={selected === e.id}
                      onOpen={() => setSelected(e.id)}
                    />
                  ))}
                </tbody>
              </table>
              <Pager
                summary={
                  <>
                    {start}–{start + rows.length - 1}
                    {total != null && (
                      <>
                        {" "}
                        of{" "}
                        <span className="num">
                          {total.toLocaleString("en-US")}
                        </span>
                      </>
                    )}{" "}
                    events
                  </>
                }
                hasPrevious={cursors.length > 1}
                hasNext={!!page?.next_cursor}
                onPrevious={() => setCursors((c) => c.slice(0, -1))}
                onNext={() =>
                  page?.next_cursor &&
                  setCursors((c) => [...c, page.next_cursor!])
                }
              />
            </>
          )}
        </div>
      </section>

      {selected && (
        <EventDetails
          id={selected}
          label={typeLabel.get(
            rows.find((r) => r.id === selected)?.event_type ?? "",
          )}
          onClose={() => setSelected(null)}
          onLink={(p) => patch(p)}
        />
      )}

      <CustomRange
        open={customOpen}
        onClose={() => setCustomOpen(false)}
        onApply={(from, to) => {
          patch({ rangeLabel: "Custom", from, to });
          setCustomOpen(false);
        }}
      />
      <ReauthDialog
        open={reauth != null}
        onClose={() => setReauth(null)}
        onDone={() => {
          const again = reauth;
          setReauth(null);
          again?.();
        }}
      />
    </div>
  );
}

function IntegrityBar({
  status,
  loading,
  failed,
  lastRun,
  verifying,
}: {
  status?: AuditStatus;
  loading: boolean;
  failed: boolean;
  lastRun: { result: string; firstBad: number | null } | null;
  verifying: boolean;
}) {
  const st = status;
  if (loading)
    return (
      <div className="integrity" aria-busy="true">
        <Skeleton width={320} height={20} />
      </div>
    );
  if (failed || !st)
    return (
      <div className="integrity" role="status">
        <Badge variant="neutral" icon="circle-help">
          Integrity status unavailable
        </Badge>
      </div>
    );
  const state = verifying ? "verifying" : st.state;
  const badge: { variant: BadgeVariant; icon: string; label: string } =
    state === "verified"
      ? { variant: "success", icon: "circle-check", label: "Chain verified" }
      : state === "verifying"
        ? { variant: "info", icon: "loader", label: "Verifying" }
        : state === "unverified"
          ? {
              variant: "warning",
              icon: "triangle-alert",
              label: "Not verified yet",
            }
          : {
              variant: "danger",
              icon: "shield-alert",
              label:
                state === "mismatch" ? "Chain mismatch" : "Verification error",
            };
  return (
    <>
      <div className="integrity" role="status">
        <Badge variant={badge.variant} icon={badge.icon}>
          {badge.label}
        </Badge>
        {st.last_checkpoint ? (
          <span>
            Checkpoint{" "}
            <span className="num">
              {(st.last_checkpoint.chain_seq ?? 0).toLocaleString("en-US")}
            </span>{" "}
            signed {formatDateTime(st.last_checkpoint.signed_at)}
            {st.next_checkpoint_at && (
              <> · next {formatDateTime(st.next_checkpoint_at)}</>
            )}
          </span>
        ) : (
          <span>No checkpoint yet</span>
        )}
        {st.last_verification_at && (
          <span>Last verified {formatDateTime(st.last_verification_at)}</span>
        )}
        {st.state === "mismatch" && st.first_bad_seq != null && (
          <span>
            First bad sequence{" "}
            <span className="num">
              {st.first_bad_seq.toLocaleString("en-US")}
            </span>
          </span>
        )}
        {lastRun && lastRun.result !== "ok" && (
          <span>
            Last run:{" "}
            {lastRun.result === "mismatch"
              ? `mismatch at ${lastRun.firstBad ?? "unknown"}`
              : "failed"}
          </span>
        )}
        {st.unsealed_count > 0 && (
          <span>
            <span className="num">{st.unsealed_count}</span> waiting to be
            sealed
          </span>
        )}
      </div>
      {st.kill_switch?.active && (
        <div className="audit-banner">
          <Banner tone="danger">
            The audit kill switch is on
            {st.kill_switch.since
              ? ` since ${formatDateTime(st.kill_switch.since)}`
              : ""}
            . File and account actions are blocked until the audit store is
            healthy.
            {st.kill_switch.reason ? ` Reason: ${st.kill_switch.reason}.` : ""}
          </Banner>
        </div>
      )}
    </>
  );
}

function EventRow({
  e,
  label,
  selected,
  onOpen,
}: {
  e: AuditEventSummary;
  label?: string;
  selected: boolean;
  onOpen: () => void;
}) {
  const actor = actorName(e.actor);
  const actorSub = e.actor.client?.name ?? e.actor.role ?? "";
  // A summary that only repeats the event (its type or label) says nothing new about the target.
  const sameAsEvent = (t?: string | null) =>
    !!t &&
    [e.event_type, label ?? ""].some(
      (x) => x && x.trim().toLowerCase() === t.trim().toLowerCase(),
    );
  const target =
    e.object?.path ??
    e.object?.name ??
    (sameAsEvent(e.summary) ? "" : (e.summary ?? ""));
  const ob = OUTCOME_BADGE[e.outcome] ?? OUTCOME_BADGE.unknown!;
  const unverifiable = e.completeness === "unverifiable";
  const channelLabel = e.channel
    ? (CHANNEL_LABEL[e.channel] ?? e.channel)
    : null;
  return (
    <tr
      tabIndex={0}
      aria-selected={selected}
      className={selected ? "is-selected" : undefined}
      onClick={onOpen}
      onKeyDown={(ev) => {
        if (ev.key === "Enter" || ev.key === " ") {
          ev.preventDefault();
          onOpen();
        }
      }}
    >
      <td
        className={`num time${unverifiable ? " tall" : ""}`}
        title={fullLocal(e.occurred_at)}
      >
        <span className="cell-2">
          <span className="top">{timeOf(e.occurred_at)}</span>
          <span className="sub">{dayOf(e.occurred_at)}</span>
        </span>
      </td>
      <td className={unverifiable ? "tall" : undefined}>
        <span className="cell-2">
          <span className="top">{actor}</span>
          {actorSub && <span className="sub">{actorSub}</span>}
        </span>
      </td>
      <td className={unverifiable ? "tall" : undefined} title={e.event_type}>
        <span className="cell-2">
          <span className="top">{label ?? e.event_type}</span>
        </span>
      </td>
      <td className={unverifiable ? "tall" : undefined}>
        <span className="cell-2">
          <span className="top">{breakable(target)}</span>
          <span className="sub">{e.project?.name ?? "No project"}</span>
        </span>
      </td>
      <td className={unverifiable ? "tall" : undefined}>
        {channelLabel && <ChannelTag channel={channelLabel as Channel} />}
      </td>
      <td className={unverifiable ? "tall" : undefined}>
        <span className="mono">{e.source_ip ?? ""}</span>
      </td>
      <td className={unverifiable ? "tall is-open" : undefined}>
        <Badge variant={ob.variant}>{ob.label}</Badge>
        {unverifiable && (
          <div className="caveat">
            <Icon name="triangle-alert" />
            <span>Completeness unverifiable</span>
          </div>
        )}
      </td>
    </tr>
  );
}

function Hash({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="hash">
      <span className="mono" title={value}>
        {shortHash(value)}
      </span>
      <IconButton
        icon={copied ? "check" : "copy"}
        size="sm"
        aria-label={`Copy ${label}`}
        onClick={() => {
          void navigator.clipboard?.writeText(value).then(() => {
            setCopied(true);
            window.setTimeout(() => setCopied(false), 1500);
          });
        }}
      />
    </div>
  );
}

function EventDetails({
  id,
  label,
  onClose,
  onLink,
}: {
  id: string;
  label?: string;
  onClose: () => void;
  onLink: (p: Partial<Filters>) => void;
}) {
  const [tab, setTab] = useState("details");
  const q = useQuery({
    queryKey: ["audit", "event", id],
    queryFn: async () =>
      unwrap(
        await client.GET("/admin/audit/events/{event_id}", {
          params: { path: { event_id: id } },
        }),
      ),
    retry: false,
  });
  const d = q.data;
  const title = label ?? d?.event_type ?? "Event";
  return (
    <ResizablePane {...PANES.details}>
    <DetailsPanel
      id="audit-details"
      title={title}
      onClose={onClose}
      tabs={[
        {
          id: "details",
          label: "Details",
          content: q.isPending ? (
            <Skeleton height={120} />
          ) : q.isError ? (
            <Banner
              tone="danger"
              actions={
                <Button size="sm" onClick={() => void q.refetch()}>
                  Try again
                </Button>
              }
            >
              This event could not be loaded.
            </Banner>
          ) : (
            d && <DetailTab d={d} onLink={onLink} />
          ),
        },
        {
          id: "integrity",
          label: "Integrity",
          content: d ? <IntegrityTab d={d} /> : <Skeleton height={80} />,
        },
      ]}
      activeTab={tab}
      onTabChange={setTab}
    />
    </ResizablePane>
  );
}

function DetailTab({
  d,
  onLink,
}: {
  d: AuditEventDetail;
  onLink: (p: Partial<Filters>) => void;
}) {
  const ob = OUTCOME_BADGE[d.outcome] ?? OUTCOME_BADGE.unknown!;
  const meta = d.metadata ?? {};
  const sha = typeof meta.sha256 === "string" ? meta.sha256 : null;
  const items = [
    { key: "Event ID", value: <span className="mono">{d.id}</span> },
    {
      key: "Sequence",
      value: (
        <span className="num">
          {d.chain_seq != null
            ? d.chain_seq.toLocaleString("en-US")
            : "Not sealed yet"}
        </span>
      ),
    },
    {
      key: "Time (UTC)",
      value: <span className="num">{utcStamp(d.occurred_at)}</span>,
    },
    {
      key: "Time (local)",
      value: <span className="num">{fullLocal(d.occurred_at)}</span>,
    },
    {
      key: "Actor",
      value: (
        <>
          {actorName(d.actor)}
          <br />
          <span className="meta">
            {[d.actor.client?.name, d.actor.role].filter(Boolean).join(" · ")}
          </span>
        </>
      ),
    },
    ...(d.session_ref
      ? [
          {
            key: "Session",
            value: <span className="mono">{d.session_ref}</span>,
          },
        ]
      : []),
    {
      key: "Channel",
      value: d.channel ? (
        <ChannelTag
          channel={(CHANNEL_LABEL[d.channel] ?? d.channel) as Channel}
        />
      ) : (
        ""
      ),
    },
    {
      key: "Source IP",
      value: <span className="mono">{d.source_ip ?? ""}</span>,
    },
    ...(d.user_agent ? [{ key: "User agent", value: d.user_agent }] : []),
    { key: "Project", value: d.project?.name ?? "None" },
    ...(d.object?.path
      ? [
          {
            key: "Path",
            value: (
              <span className="mono path">{breakable(d.object.path)}</span>
            ),
          },
        ]
      : []),
    ...(d.object?.target_path
      ? [
          {
            key: "Moved to",
            value: (
              <span className="mono path">
                {breakable(d.object.target_path)}
              </span>
            ),
          },
        ]
      : []),
    ...(typeof meta.size_bytes === "number"
      ? [
          {
            key: "Size",
            value: (
              <span className="num">
                {meta.size_bytes.toLocaleString("en-US")} bytes
              </span>
            ),
          },
        ]
      : []),
    ...(sha
      ? [
          {
            key: "File SHA-256",
            value: <Hash value={sha} label="file SHA-256" />,
          },
        ]
      : []),
    {
      key: "Outcome",
      value: (
        <>
          {ob.label}
          {d.failure_reason ? ` · ${d.failure_reason}` : ""}
          {typeof meta.disposition === "string" ? ` · ${meta.disposition}` : ""}
        </>
      ),
    },
  ];
  const extra = Object.entries(meta).filter(
    ([k]) => !["sha256", "size_bytes", "disposition"].includes(k),
  );
  return (
    <>
      <div className="audit-detail-head">
        <span className="mono meta">{d.event_type}</span>
        <Badge variant={ob.variant}>{ob.label}</Badge>
      </div>
      <div style={{ marginTop: "var(--space-2)" }}>
        <KeyValue items={items} />
      </div>
      {extra.length > 0 && (
        <>
          <h3 className="section-title">Metadata</h3>
          <pre className="audit-pre">
            {JSON.stringify(Object.fromEntries(extra), null, 2)}
          </pre>
        </>
      )}
      {(d.previous_value || d.new_value) && (
        <>
          <h3 className="section-title">Change</h3>
          <pre className="audit-pre">
            {JSON.stringify(
              { before: d.previous_value, after: d.new_value },
              null,
              2,
            )}
          </pre>
        </>
      )}
      <div
        style={{
          display: "flex",
          gap: "var(--space-2)",
          flexWrap: "wrap",
          marginTop: "var(--space-4)",
        }}
      >
        {d.session_ref && (
          <Button
            size="sm"
            onClick={() => onLink({ sessionRef: d.session_ref ?? undefined })}
          >
            Same session
          </Button>
        )}
        {d.transfer_id && (
          <Button
            size="sm"
            onClick={() => onLink({ transferId: d.transfer_id ?? undefined })}
          >
            Same transfer
          </Button>
        )}
        {d.correlation_id && (
          <Button
            size="sm"
            onClick={() =>
              onLink({ correlationId: d.correlation_id ?? undefined })
            }
          >
            Same request
          </Button>
        )}
      </div>
    </>
  );
}

function IntegrityTab({ d }: { d: AuditEventDetail }) {
  const i = d.integrity;
  return (
    <>
      <div style={{ marginTop: "var(--space-2)" }}>
        <KeyValue
          items={[
            {
              key: "Content hash",
              value: <Hash value={i.content_hash} label="content hash" />,
            },
            ...(i.prev_hash
              ? [
                  {
                    key: "Previous hash",
                    value: <Hash value={i.prev_hash} label="previous hash" />,
                  },
                ]
              : []),
            ...(i.chain_hash
              ? [
                  {
                    key: "Chain hash",
                    value: <Hash value={i.chain_hash} label="chain hash" />,
                  },
                ]
              : []),
            {
              key: "Sequence",
              value: (
                <span className="num">
                  {i.chain_seq != null
                    ? i.chain_seq.toLocaleString("en-US")
                    : "Not sealed yet"}
                </span>
              ),
            },
            ...(i.sealed_at
              ? [{ key: "Sealed", value: formatDateTime(i.sealed_at) }]
              : []),
          ]}
        />
      </div>
      <div className="seal" style={{ marginTop: "var(--space-3)" }}>
        <Icon name={i.sealed ? "circle-check" : "clock"} />
        {i.checkpoint_seq != null ? (
          <>
            Sealed in checkpoint{" "}
            <span className="num">
              {i.checkpoint_seq.toLocaleString("en-US")}
            </span>
          </>
        ) : i.sealed ? (
          "Sealed, waiting for the next checkpoint"
        ) : (
          "Waiting to be sealed"
        )}
      </div>
      {i.verification === "mismatch" && (
        <Banner tone="danger">
          This event does not match the chain. Verify the log and contact your
          security lead.
        </Banner>
      )}
    </>
  );
}

function CustomRange({
  open,
  onClose,
  onApply,
}: {
  open: boolean;
  onClose: () => void;
  onApply: (from?: string, to?: string) => void;
}) {
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const bad = !!from && !!to && new Date(from) >= new Date(to);
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="Custom date range"
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button
            variant="primary"
            disabled={(!from && !to) || bad}
            onClick={() =>
              onApply(
                from ? new Date(from).toISOString() : undefined,
                to ? new Date(to).toISOString() : undefined,
              )
            }
          >
            Apply
          </Button>
        </>
      }
    >
      <TextField
        label="From"
        type="datetime-local"
        value={from}
        onChange={(e) => setFrom(e.target.value)}
      />
      <TextField
        label="To"
        type="datetime-local"
        value={to}
        error={bad ? "End must be after the start." : undefined}
        onChange={(e) => setTo(e.target.value)}
      />
    </Dialog>
  );
}
