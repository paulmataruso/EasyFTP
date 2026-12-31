// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Demo data: a one-button way for an admin to fill a fresh install with sample
// content, held in a single demo client/project and a top-level "Demo" folder,
// all tagged is_demo so it can be removed completely with one button. Seeding is
// admin-triggered (never automatic); the teardown is a hard, idempotent delete.

const demoFolderName = "Demo"

// demoStatus counts the is_demo entities.
func (s *Server) demoStatus(ctx context.Context) (gen.DemoDataStatus, error) {
	clients, err := s.q.CountDemoClients(ctx)
	if err != nil {
		return gen.DemoDataStatus{}, err
	}
	projects, err := s.q.CountDemoProjects(ctx)
	if err != nil {
		return gen.DemoDataStatus{}, err
	}
	fileCount, err := s.q.CountDemoFiles(ctx)
	if err != nil {
		return gen.DemoDataStatus{}, err
	}
	return gen.DemoDataStatus{
		Present:  clients > 0 || projects > 0,
		Clients:  int(clients),
		Projects: int(projects),
		Files:    int(fileCount),
	}, nil
}

// GetDemoData implements GET /admin/demo-data.
func (s *Server) GetDemoData(ctx context.Context, _ gen.GetDemoDataRequestObject) (gen.GetDemoDataResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	st, err := s.demoStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetDemoData200JSONResponse(st), nil
}

// demoDir is the configured demo content directory ("" when unset).
func demoDir() string {
	if d := strings.TrimSpace(os.Getenv("EASYFTP_DEMO_DIR")); d != "" {
		return d
	}
	return config.DemoDirDefault
}

// SeedDemoData implements POST /admin/demo-data. It creates one demo client, its
// master user and a demo project with a "Demo" folder, then uploads every file
// found under the demo content directory into that folder. 409 demo_exists when
// demo data is already present.
func (s *Server) SeedDemoData(ctx context.Context, _ gen.SeedDemoDataRequestObject) (gen.SeedDemoDataResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	p, err := s.requireSession(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.demoStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	if st.Present {
		return nil, cpConflict("demo_exists")
	}
	dataRoot := os.Getenv("EASYFTP_DATA_ROOT")
	if dataRoot == "" {
		return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The data root is not configured", RetryAfterSeconds: 30}
	}

	short := ids.New()[:8]
	clientID, userID, projID, storageKey := ids.NewUUID(), ids.NewUUID(), ids.NewUUID(), ids.NewUUID()
	clientIDs, userIDs, projIDs := ids.String(clientID), ids.String(userID), ids.String(projID)
	username := "demo-" + short
	clientName, projName := "Demo Company", "Demo Project"

	dir := cpProjectDir(dataRoot, ids.String(storageKey))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		_ = os.RemoveAll(filepath.Dir(dir))
		return nil, &ProblemError{Status: 503, Code: "unavailable", Detail: "The project folder could not be created", RetryAfterSeconds: 30}
	}

	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		if _, err := q.CreateClient(ctx, sqlc.CreateClientParams{
			ID: clientID, Name: clientName, Code: "demo-" + short, AllowedProtocols: []string{},
			SharingEnabled: true, UploadRequestsEnabled: true, CreatedBy: cpActorUUID(p), IsDemo: true,
		}); err != nil {
			return err
		}
		if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.created", audit.OutcomeSuccess,
			auditlog.Client(clientIDs), auditlog.Object("client", clientIDs, clientName))); err != nil {
			return err
		}
		if _, err := q.CreateUser(ctx, sqlc.CreateUserParams{
			ID: userID, Kind: "client", Username: username, DisplayName: "Demo Master", Status: "invited",
			ClientID: clientID, ClientRole: cpPGText("master"), AllowedProtocols: []string{}, SecurityStamp: newStamp(),
			CreatedBy: cpActorUUID(p), IsDemo: true,
		}); err != nil {
			return err
		}
		if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.created", audit.OutcomeSuccess,
			auditlog.Object("user", userIDs, username), auditlog.Client(clientIDs), auditlog.Meta("role", "master"))); err != nil {
			return err
		}
		if _, err := q.CreateProject(ctx, sqlc.CreateProjectParams{
			ID: projID, Code: "DEMO-" + short, Name: projName, PrimaryClientID: clientID,
			SharingEnabled: true, StorageKey: storageKey, CreatedBy: cpActorUUID(p), IsDemo: true,
		}); err != nil {
			return err
		}
		return s.writeAudit(ctx, tx, auditlog.New(ctx, "project.created", audit.OutcomeSuccess,
			auditlog.Project(projIDs), auditlog.Client(clientIDs), auditlog.Object("project", projIDs, projName),
			auditlog.NewValue(map[string]any{"code": "DEMO-" + short, "name": projName})))
	})
	if err != nil {
		_ = os.RemoveAll(filepath.Dir(dir)) // best effort: nothing committed
		return nil, mapErr(err)
	}
	s.cpEnsureFolder(ctx, projIDs)
	s.prop.ProjectChanged(projIDs)

	// Create the "Demo" folder and upload the sample files through the storage
	// core (the same primitives an upload uses). Missing content is not an error.
	if err := s.seedDemoContent(ctx, projID); err != nil {
		return nil, mapErr(err)
	}

	st, err = s.demoStatus(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.SeedDemoData201JSONResponse(st), nil
}

// seedDemoContent creates the top-level "Demo" folder in the project and uploads
// every regular file under the demo content directory into it (recreating any
// sub-directory structure). It reuses CreateFolder and IngestFromStaging so the
// nodes, versions, index rows and audit events are produced exactly as a real
// upload. An empty or missing content directory leaves just the folder.
func (s *Server) seedDemoContent(ctx context.Context, projID pgtype.UUID) error {
	svc := s.d.Ext.Files
	if svc == nil || svc.FS == nil {
		return nil // storage core not wired (bare stub): client/project exist, no files
	}
	actor := filesActor(ctx)
	root, err := svc.CreateFolder(ctx, actor, projID, pgtype.UUID{}, demoFolderName)
	if err != nil {
		return err
	}
	src := demoDir()
	info, statErr := os.Stat(src)
	if statErr != nil || !info.IsDir() {
		return nil // no content directory: just the empty "Demo" folder
	}
	// folderID maps a POSIX-relative directory under src ("" = the "Demo" folder)
	// to its node id, so a file's parent folder is already created when we reach it.
	folderID := map[string]pgtype.UUID{"": root.ID}
	staging := filepath.Join(svc.FS.Dir(), "staging", "tus")
	if err := os.MkdirAll(staging, 0o750); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.IsDir() {
			parent := folderID[parentDir(relSlash)]
			n, err := svc.CreateFolder(ctx, actor, projID, parent, d.Name())
			if err != nil {
				return err
			}
			folderID[relSlash] = n.ID
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return s.ingestDemoFile(ctx, svc, actor, projID, staging, path, relSlash)
	})
}

// ingestDemoFile copies one source file into staging and finalizes it as a new
// file node under "/Demo/<rel>" through the normal upload-ingest primitive.
func (s *Server) ingestDemoFile(ctx context.Context, svc *files.Service, actor files.Actor, projID pgtype.UUID, staging, srcPath, relSlash string) error {
	name := ids.New()
	stagePath := filepath.Join(staging, name)
	if err := copyToStaging(srcPath, stagePath); err != nil {
		return err
	}
	_, err := svc.IngestFromStaging(ctx, files.IngestParams{
		ProjectID:   projID,
		Path:        "/" + demoFolderName + "/" + relSlash,
		StagingFile: "tus/" + name,
		Actor:       actor,
		Conflict:    files.ConflictFail,
		TransferID:  ids.New(),
	})
	if err != nil {
		_ = os.Remove(stagePath) // ingest moves it on success; clean up on failure
	}
	return err
}

func copyToStaging(srcPath, stagePath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(stagePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(stagePath)
		return err
	}
	return out.Close()
}

// parentDir is the POSIX parent of a relative path ("" for a top-level entry).
func parentDir(relSlash string) string {
	i := strings.LastIndex(relSlash, "/")
	if i < 0 {
		return ""
	}
	return relSlash[:i]
}

// DeleteDemoData implements DELETE /admin/demo-data: a hard, idempotent teardown
// of every is_demo project (with its on-disk storage), user and client. Requires
// step-up.
func (s *Server) DeleteDemoData(ctx context.Context, _ gen.DeleteDemoDataRequestObject) (gen.DeleteDemoDataResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapProjectsManage); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(ctx); err != nil {
		return nil, err
	}
	dataRoot := os.Getenv("EASYFTP_DATA_ROOT")

	var removed gen.DemoDataRemoved
	var storageKeys []string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		fileCount, err := q.CountDemoFiles(ctx)
		if err != nil {
			return err
		}
		projects, err := q.ListDemoProjects(ctx)
		if err != nil {
			return err
		}
		users, err := q.ListDemoUsers(ctx)
		if err != nil {
			return err
		}
		clients, err := q.ListDemoClients(ctx)
		if err != nil {
			return err
		}
		for _, pr := range projects {
			if err := demoDeleteProjectRows(ctx, q, pr.ID); err != nil {
				return err
			}
			if _, err := q.DeleteDemoProjectRow(ctx, pr.ID); err != nil {
				return err
			}
			storageKeys = append(storageKeys, ids.String(pr.StorageKey))
			if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "project.purged", audit.OutcomeSuccess,
				auditlog.Project(ids.String(pr.ID)), auditlog.Client(ids.String(pr.PrimaryClientID)),
				auditlog.Object("project", ids.String(pr.ID), pr.Name))); err != nil {
				return err
			}
		}
		if _, err := q.DeleteDemoUsers(ctx); err != nil {
			return err
		}
		for _, u := range users {
			if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "account.user.deleted", audit.OutcomeSuccess,
				auditlog.Object("user", ids.String(u.ID), u.Username))); err != nil {
				return err
			}
		}
		if _, err := q.DeleteDemoClients(ctx); err != nil {
			return err
		}
		for _, c := range clients {
			if err := s.writeAudit(ctx, tx, auditlog.New(ctx, "account.client.deleted", audit.OutcomeSuccess,
				auditlog.Client(ids.String(c.ID)), auditlog.Object("client", ids.String(c.ID), c.Name))); err != nil {
				return err
			}
		}
		removed = gen.DemoDataRemoved{Clients: len(clients), Projects: len(projects), Files: int(fileCount)}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	// DB cascade does not touch the bytes on disk: remove each demo project's
	// storage directory (live, versions and trash share the storage key).
	if dataRoot != "" {
		for _, key := range storageKeys {
			_ = os.RemoveAll(filepath.Dir(cpProjectDir(dataRoot, key)))
			_ = os.RemoveAll(filepath.Join(dataRoot, "versions", key))
			_ = os.RemoveAll(filepath.Join(dataRoot, "trash", key))
		}
	}
	return gen.DeleteDemoData200JSONResponse(removed), nil
}

// demoDeleteProjectRows removes a project's dependent rows that do NOT cascade on
// a project delete (file nodes/versions, usage, grants, member access, folder
// rules, quarantine and trash). The rows that do cascade go with the project.
func demoDeleteProjectRows(ctx context.Context, q *sqlc.Queries, projectID pgtype.UUID) error {
	if err := q.DeleteProjectFileVersions(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectFileNodes(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectUsage(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectGrants(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectMemberAccess(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectFolderRules(ctx, projectID); err != nil {
		return err
	}
	if err := q.DeleteProjectQuarantine(ctx, projectID); err != nil {
		return err
	}
	return q.DeleteProjectTrash(ctx, projectID)
}
