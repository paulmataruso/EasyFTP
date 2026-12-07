// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/files"
	"github.com/paulmataruso/easyftp/internal/files/reconcile"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
)

// hookIndexer keeps the file index current after SFTP/FTPS/WebDAV operations. It
// writes no audit events (the hook capture already did) and never fails the hook.
type hookIndexer struct {
	files *files.Service
	rec   *reconcile.Reconciler
	log   *slog.Logger

	mu      sync.Mutex
	running map[string]bool // project id -> a repair is running
	again   map[string]*files.Actor
}

func newHookIndexer(f *files.Service, log *slog.Logger) *hookIndexer {
	return &hookIndexer{files: f, rec: &reconcile.Reconciler{Files: f, Log: log}, log: log,
		running: map[string]bool{}, again: map[string]*files.Actor{}}
}

func quietActor(userID, username, source string) files.Actor {
	a := files.Actor{Quiet: true, Source: audit.Source(source), UserID: userID, Username: username, Type: audit.ActorUser}
	if userID == "" || !ids.Valid(userID) {
		a.Type, a.UserID, a.Username = audit.ActorSystem, "", ""
	}
	return a
}

func (h *hookIndexer) SyncPath(ctx context.Context, projectID, path, userID, username, source string) error {
	pid, err := ids.Parse(projectID)
	if err != nil {
		return err
	}
	_, err = h.files.IndexExternal(ctx, quietActor(userID, username, source), pid, path, files.ExternalOpts{})
	return err
}

func (h *hookIndexer) TrashPath(ctx context.Context, projectID, path, userID, username, source string) error {
	pid, err := ids.Parse(projectID)
	if err != nil {
		return err
	}
	return h.files.TrashPath(ctx, quietActor(userID, username, source), pid, path)
}

// SyncProject repairs the project index in the background; calls that arrive while a
// repair runs coalesce into one more run.
func (h *hookIndexer) SyncProject(projectID, userID, username, source string) {
	a := quietActor(userID, username, source)
	h.mu.Lock()
	if h.running[projectID] {
		h.again[projectID] = &a
		h.mu.Unlock()
		return
	}
	h.running[projectID] = true
	h.mu.Unlock()
	go func() {
		for {
			h.runOnce(projectID, a)
			h.mu.Lock()
			next := h.again[projectID]
			delete(h.again, projectID)
			if next == nil {
				delete(h.running, projectID)
				h.mu.Unlock()
				return
			}
			a = *next
			h.mu.Unlock()
		}
	}()
}

func (h *hookIndexer) runOnce(projectID string, a files.Actor) {
	pid, err := ids.Parse(projectID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := h.rec.RunProjectAs(ctx, pid, a); err != nil {
		h.log.Warn("sftpgo index repair failed", "project", projectID, "err", err)
	}
}
