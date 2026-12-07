// SPDX-License-Identifier: AGPL-3.0-only

import { useState } from "react";
import {
  useInfiniteQuery,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { client, unwrap } from "../../api/client";
import type { components } from "../../api/schema";
import { Icon } from "../../components/Icon";
import {
  Badge,
  Banner,
  Button,
  DataTable,
  Dialog,
  DropdownMenu,
  EmptyState,
  IconButton,
  Seg,
  Skeleton,
  TextField,
  useToast,
  type BadgeVariant,
  type Column,
} from "../../components/ui";
import { useSession } from "../../session";
import { CreateShareDialog } from "./CreateShareDialog";
import { formatDate, messageOf } from "./format";

type ShareLink = components["schemas"]["ShareLink"];
type Scope = "mine" | "team";

export interface SharesSearch {
  /** Node id to share; opens the create dialog. */
  node?: string;
  name?: string;
  project?: string;
}

function statusBadge(s: ShareLink): {
  variant: BadgeVariant;
  icon: string;
  label: string;
} {
  switch (s.status) {
    case "active": {
      const soon =
        s.expires_at &&
        new Date(s.expires_at).getTime() - Date.now() < 86_400_000;
      return soon
        ? { variant: "warning", icon: "triangle-alert", label: "Expires soon" }
        : { variant: "success", icon: "circle-check", label: "Active" };
    }
    case "expired":
      return { variant: "neutral", icon: "clock", label: "Expired" };
    case "revoked":
      return { variant: "neutral", icon: "ban", label: "Turned off" };
    case "locked":
      return {
        variant: "warning",
        icon: "lock",
        label: "Locked after failed passwords",
      };
    default:
      return { variant: "neutral", icon: "ban", label: "Turned off by policy" };
  }
}

export function SharesPage({ search }: { search: SharesSearch }) {
  return <SharesContent search={search} />;
}

function SharesContent({ search }: { search: SharesSearch }) {
  const session = useSession();
  const navigate = useNavigate();
  const toast = useToast();
  const qc = useQueryClient();
  const isMaster =
    session.user.kind === "client" && session.user.client_role === "master";
  const [scope, setScope] = useState<Scope>("mine");
  const [revoking, setRevoking] = useState<ShareLink | null>(null);
  const [reason, setReason] = useState("");

  const enabled = session.features.sharing_enabled;
  const list = useInfiniteQuery({
    queryKey: ["shares", scope],
    enabled,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) =>
      unwrap(
        await client.GET("/shares", {
          params: { query: { scope, cursor: pageParam, limit: 50 } },
        }),
      ),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  });

  const revoke = useMutation({
    mutationFn: async (s: ShareLink) =>
      unwrap(
        await client.POST("/shares/{share_id}/revoke", {
          params: { path: { share_id: s.id } },
          body: reason.trim() ? { reason: reason.trim() } : {},
        }),
      ),
    onSuccess: (_d, s) => {
      void qc.invalidateQueries({ queryKey: ["shares"] });
      toast.show({ message: `Link to ${s.node.name} turned off` });
      closeRevoke();
    },
  });

  function closeRevoke() {
    setRevoking(null);
    setReason("");
    revoke.reset();
  }

  const items = list.data?.pages.flatMap((p) => p.items) ?? [];

  const columns: Column<ShareLink>[] = [
    {
      id: "item",
      header: "Item",
      cell: (s) => (
        <span className="cell-name">
          <Icon
            name={s.node.kind === "dir" ? "folder" : "file"}
            className={s.node.kind === "dir" ? "icon--folder" : undefined}
          />
          <span className="name">{s.node.name}</span>
          <span className="muted" style={{ marginLeft: "var(--space-2)" }}>
            {s.project.name}
          </span>
        </span>
      ),
    },
    {
      id: "type",
      header: "Type",
      width: "130px",
      cell: (s) =>
        s.kind === "upload_request" ? "Upload request" : "Download link",
    },
    {
      id: "by",
      header: "Created by",
      width: "130px",
      cell: (s) => s.created_by.display_name,
    },
    {
      id: "created",
      header: "Created",
      width: "110px",
      cell: (s) => formatDate(s.created_at),
    },
    {
      id: "expires",
      header: "Expires",
      width: "120px",
      cell: (s) => (s.expires_at ? formatDate(s.expires_at) : "No expiry"),
    },
    {
      id: "protection",
      header: "Protection",
      width: "130px",
      cell: (s) =>
        s.password_protected || s.require_email_otp ? (
          <span className="inline">
            <Icon name="lock" size="sm" />
            {s.password_protected && s.require_email_otp
              ? "Password and code"
              : s.password_protected
                ? "Password"
                : "Email code"}
          </span>
        ) : (
          <span className="muted">None</span>
        ),
    },
    {
      id: "downloads",
      header: "Downloads",
      width: "100px",
      numeric: true,
      cell: (s) => (s.kind === "upload_request" ? "—" : s.download_count),
    },
    {
      id: "status",
      header: "Status",
      width: "190px",
      cell: (s) => {
        const b = statusBadge(s);
        return (
          <Badge variant={b.variant} icon={b.icon}>
            {b.label}
          </Badge>
        );
      },
    },
  ];

  function closeCreate() {
    void navigate({ to: "/shares", search: {}, replace: true });
  }

  let body;
  if (!enabled) {
    body = (
      <EmptyState icon="link" title="Sharing is turned off">
        Links to files and folders are not available right now. Ask your
        administrator if you need to send something to someone outside your
        team.
      </EmptyState>
    );
  } else if (list.isPending) {
    body = (
      <div
        className="panel__body"
        aria-busy="true"
        aria-label="Loading shared links"
      >
        <Skeleton height={20} style={{ marginBottom: 12 }} />
        <Skeleton height={20} style={{ marginBottom: 12 }} />
        <Skeleton height={20} />
      </div>
    );
  } else if (list.isError) {
    body = (
      <div className="panel__body">
        <Banner
          tone="danger"
          actions={
            <Button size="sm" onClick={() => void list.refetch()}>
              Try again
            </Button>
          }
        >
          Shared links could not be loaded. {messageOf(list.error, "")}
        </Banner>
      </div>
    );
  } else if (items.length === 0) {
    body = (
      <EmptyState icon="link" title="No shared links yet">
        To share a file or folder, open it in Files and choose Share from its
        menu.
      </EmptyState>
    );
  } else {
    body = (
      <div className="panel__body--flush" style={{ overflow: "auto" }}>
        <DataTable
          label="Shared links"
          plain
          selectable={false}
          columns={columns}
          rows={items}
          getRowId={(s) => s.id}
          rowActions={(s) =>
            s.status === "revoked" || s.status === "expired" ? null : (
              <DropdownMenu
                label={`Actions for ${s.node.name}`}
                align="end"
                items={[
                  {
                    id: "revoke",
                    label: "Turn off link",
                    icon: "ban",
                    danger: true,
                    onSelect: () => setRevoking(s),
                  },
                ]}
                trigger={(p) => (
                  <IconButton
                    icon="ellipsis"
                    size="sm"
                    aria-label={`More actions for ${s.node.name}`}
                    {...p}
                  />
                )}
              />
            )
          }
          footer={
            list.hasNextPage ? (
              <div style={{ padding: "var(--space-3)", textAlign: "center" }}>
                <Button
                  disabled={list.isFetchingNextPage}
                  onClick={() => void list.fetchNextPage()}
                >
                  {list.isFetchingNextPage ? "Loading" : "Show more"}
                </Button>
              </div>
            ) : null
          }
        />
      </div>
    );
  }

  return (
    <main className="page">
      <div className="page-title">
        <div>
          <h1>Shared links</h1>
          <p>
            {isMaster && scope === "team"
              ? "Links created by anyone on your team."
              : "Links you created for people outside your team."}
          </p>
        </div>
        {isMaster && enabled && (
          <Seg
            label="Whose links"
            value={scope}
            onChange={setScope}
            options={[
              { value: "mine", label: "Mine" },
              { value: "team", label: "Team" },
            ]}
          />
        )}
      </div>
      <section className="panel" aria-label="Shared links">
        {body}
      </section>

      <ConfirmRevoke
        link={revoking}
        reason={reason}
        onReason={setReason}
        pending={revoke.isPending}
        error={
          revoke.isError
            ? messageOf(
                revoke.error,
                "The link could not be turned off. Try again.",
              )
            : null
        }
        onClose={closeRevoke}
        onConfirm={() => revoking && revoke.mutate(revoking)}
      />

      {enabled && search.node && (
        <CreateShareDialog
          projectId={search.project ?? ""}
          nodeId={search.node}
          nodeName={search.name ?? "Selected item"}
          open
          onClose={closeCreate}
        />
      )}
    </main>
  );
}

function ConfirmRevoke(props: {
  link: ShareLink | null;
  reason: string;
  onReason: (v: string) => void;
  pending: boolean;
  error: string | null;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const { link } = props;
  return (
    <Dialog
      open={link != null}
      onClose={props.onClose}
      title="Turn off this link?"
      footer={
        <>
          <Button onClick={props.onClose}>Cancel</Button>
          <Button
            variant="danger"
            disabled={props.pending}
            onClick={props.onConfirm}
          >
            {props.pending ? "Turning off" : "Turn off link"}
          </Button>
        </>
      }
    >
      <p style={{ margin: 0 }}>
        Anyone who has the link to <b>{link?.node.name}</b> will lose access
        straight away. This cannot be undone; create a new link to share again.
      </p>
      <TextField
        label="Reason (optional)"
        value={props.reason}
        onChange={(e) => props.onReason(e.target.value)}
      />
      {props.error && <Banner tone="danger">{props.error}</Banner>}
    </Dialog>
  );
}
