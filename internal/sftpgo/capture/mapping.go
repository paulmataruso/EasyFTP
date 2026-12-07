// SPDX-License-Identifier: AGPL-3.0-only

package capture

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"path"
	"strings"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/audit/writer"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/sftpgo/userdef"
)

// ActionTypes lists, for every SFTPGo action EasyFTP enables, the catalogue
// event types the action can produce. The CI test asserts every type exists in
// the catalogue and that EnabledActions equals the keys of this map, so no
// enabled action can be left without an audit event type.
var ActionTypes = map[string][]string{
	ActPreUpload:   {"file.upload.started", "security.access.denied"},
	ActUpload:      {"file.upload.completed", "file.upload.failed"},
	ActPreDownload: {"file.download.started", "security.access.denied"},
	ActDownload:    {"file.download.completed", "file.download.interrupted"},
	ActPreDelete:   {"security.access.denied"}, // the delete itself is recorded by ActDelete
	ActDelete:      {"file.deleted"},
	ActRename:      {"file.renamed", "file.moved", "folder.renamed", "folder.moved"},
	ActMkdir:       {"folder.created"},
	ActRmdir:       {"folder.deleted"},
	ActCopy:        {"file.copied", "folder.copied"},
	ActSSHCmd:      {"file.previewed", "security.suspicious_activity"},
}

// FallbackType records any operation that cannot be mapped (unknown protocol,
// path outside every project, unknown command). Nothing is dropped.
const FallbackType = "security.suspicious_activity"

// SessionStarted and SessionEnded are the connect and disconnect hook events.
const (
	SessionStarted = "auth.protocol_session.started"
	SessionEnded   = "auth.protocol_session.ended"
)

// EnabledActions returns the actions the rendered sftpgo.json enables for the
// action hook, in a stable order.
func EnabledActions() []string {
	return []string{ActPreUpload, ActUpload, ActPreDownload, ActDownload, ActPreDelete, ActDelete,
		ActRename, ActMkdir, ActRmdir, ActCopy, ActSSHCmd}
}

// SyncActions are the actions SFTPGo calls synchronously and answers to. The
// pre-* actions are always synchronous in SFTPGo.
func SyncActions() []string {
	return []string{ActUpload, ActDownload, ActDelete, ActRename, ActMkdir, ActRmdir, ActCopy, ActSSHCmd}
}

// ErrNoEvent means the operation has no audit event by design (for example a
// pwd command); the caller acknowledges it.
var ErrNoEvent = errors.New("capture: operation has no audit event")

// ProjectOf is the inverse of userdef.MappedPath: it splits a real SFTPGo path
// into the project storage key and the project-relative path ("/a/b"; "/" for
// the project root).
func ProjectOf(fsPath string) (storageKey, rel string, ok bool) {
	root := userdef.ProjectsRoot + "/"
	if !strings.HasPrefix(fsPath, root) {
		return "", "", false
	}
	rest := strings.TrimPrefix(fsPath, root)
	key, tail, _ := strings.Cut(rest, "/")
	if !isUUID(key) {
		return "", "", false
	}
	switch {
	case tail == "files":
		tail = ""
	case strings.HasPrefix(tail, "files/"):
		tail = strings.TrimPrefix(tail, "files/")
	default:
		return "", "", false
	}
	rel, err := authz.NormalizePath("/" + tail)
	if err != nil {
		return "", "", false
	}
	// A mapped path never contains ".." (NormalizePath rejects it), so the
	// result stays inside the project.
	return key, rel, true
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f'):
			return false
		}
	}
	return true
}

// UserInfo is the actor resolved from the SFTPGo username.
type UserInfo struct {
	ID, Username, Kind, ClientID, Role string
}

// ProjectInfo is a project resolved from a storage key.
type ProjectInfo struct{ ID, ClientID string }

// Target carries everything resolved outside the event builder.
type Target struct {
	User       *UserInfo    // nil: the username is unknown (deleted) -> anonymous actor
	Proj       *ProjectInfo // nil: path outside every project
	Rel        string
	RelTarget  string
	TargetKey  string // storage key of the target path, when it differs from the source
	Source     audit.Source
	IsDir      bool // optional prober result for rename/copy
	TransferID string
	// Backfill marks events written by the log witness.
	Backfill bool
	// ForceFallback records the operation as a FallbackType event (used when
	// the audit writer rejected the mapped event).
	ForceFallback bool
}

// SourceFor maps SFTPGo's protocol to the audit source. FTP and FTPS are both
// "FTP" in SFTPGo: with plain FTP globally off every FTP session is FTPS.
// encrypted (log login lines) refines the answer when known.
func SourceFor(protocol string, ftpPlainEnabled bool, encrypted *bool) (audit.Source, bool) {
	switch strings.ToUpper(protocol) {
	case "SFTP", "SSH":
		return "sftp", true
	case "SCP":
		return "scp", true
	case "DAV":
		return "webdav", true
	case "FTP":
		if encrypted != nil {
			if *encrypted {
				return "ftps", true
			}
			return "ftp", true
		}
		if ftpPlainEnabled {
			return "ftp", true
		}
		return "ftps", true
	}
	return "", false
}

// TransferUUID derives a stable transfer id from the operation key, used when
// no transfer row exists (the pre-hook was missed).
func TransferUUID(baseKey string, tsNanos int64) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%d", baseKey, tsNanos))
	b := h[:16]
	b[6] = b[6]&0x0f | 0x70 // version 7 layout, accepted by the catalogue
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func request(op Op, t Target) writer.Request {
	rq := writer.Request{Source: t.Source, UserAgent: "sftpgo", SessionRef: cleanText(op.SessionID, 128)}
	if a, err := netip.ParseAddr(op.IP); err == nil {
		rq.IP = a
	}
	if t.User != nil {
		rq.ActorType, rq.ActorUserID, rq.ActorUsername = audit.ActorUser, t.User.ID, t.User.Username
		rq.ActorKind, rq.ActorRole, rq.ClientID = t.User.Kind, t.User.Role, t.User.ClientID
	} else {
		rq.ActorType, rq.ActorUsername = audit.ActorAnonymous, cleanText(op.Username, 128)
	}
	return rq
}

// BuildEvent maps one operation to its audit event. It returns ErrNoEvent for
// operations that have none by design. Operations that cannot be attributed to
// a project, or that are unknown, become a FallbackType event so they are never
// silently dropped.
func BuildEvent(op Op, t Target) (*audit.Event, error) {
	if t.ForceFallback {
		return fallback(op, t, "invalid_event"), nil
	}
	if t.Source == "" {
		return fallback(op, t, "unmapped_protocol"), nil
	}
	if t.Proj == nil {
		if op.Action == ActSSHCmd && noopCommand(op.SSHCmd) {
			return nil, ErrNoEvent
		}
		return fallback(op, t, "path_outside_project"), nil
	}
	ev := writer.NewEvent(writer.WithRequest(contextBackground, request(op, t)), "")
	ev.ClientID = t.Proj.ClientID
	ev.ProjectID = t.Proj.ID
	ev.ObjectType = "file"
	ev.ObjectPath = t.Rel
	ev.ObjectName = path.Base(t.Rel)
	ev.OccurredAt = op.TS.UTC()
	ev.Metadata = map[string]any{"protocol": string(t.Source)}
	if op.ElapsedMS > 0 {
		ev.Metadata["duration_ms"] = op.ElapsedMS
	}
	if t.Backfill {
		ev.Metadata["recovered"] = true
		ev.Metadata["note"] = "log_witness"
		ev.Source = "reconciler"
	}
	set := func(typ string) { ev.EventType = typ; setDefs(ev) }
	ok := op.Status == 1
	reason := statusReason(op.Status)
	failed := func(typ string) {
		set(typ)
		ev.Outcome, ev.FailureReason = audit.OutcomeFailure, reason
	}
	switch op.Action {
	case ActPreUpload:
		set("file.upload.started")
		ev.TransferID = t.TransferID
	case ActPreDownload:
		set("file.download.started")
		ev.TransferID = t.TransferID
	case ActUpload:
		ev.TransferID = t.TransferID
		ev.Metadata["bytes"] = op.Size
		if !ok {
			failed("file.upload.failed")
			break
		}
		set("file.upload.completed")
		if t.Source == "ftp" || t.Source == "ftps" {
			ev.Metadata["completeness"] = "unverifiable" // FTP commits an aborted upload as success
		}
	case ActDownload:
		ev.TransferID = t.TransferID
		ev.Metadata["bytes"] = op.Size
		if !ok {
			set("file.download.interrupted")
			ev.Outcome = audit.OutcomePartial
			ev.Metadata["reason"] = reason
			break
		}
		set("file.download.completed")
	case ActDelete:
		set("file.deleted")
		if !ok {
			failed("file.deleted")
		}
	case ActRmdir:
		ev.ObjectType = "folder"
		set("folder.deleted")
		if !ok {
			failed("folder.deleted")
		}
	case ActMkdir:
		ev.ObjectType = "folder"
		set("folder.created")
		if !ok {
			failed("folder.created")
		}
	case ActRename:
		ev.TargetPath = t.RelTarget
		kind := "file"
		if t.IsDir {
			kind, ev.ObjectType = "folder", "folder"
		}
		verb := "renamed"
		if path.Dir(t.Rel) != path.Dir(t.RelTarget) || t.TargetKey != "" {
			verb = "moved"
		}
		set(kind + "." + verb)
		if !ok {
			failed(kind + "." + verb)
		}
	case ActCopy:
		ev.TargetPath = t.RelTarget
		kind := "file"
		if t.IsDir {
			kind, ev.ObjectType = "folder", "folder"
		}
		set(kind + ".copied")
		if !ok {
			failed(kind + ".copied")
		}
	case ActSSHCmd:
		name := commandName(op.SSHCmd)
		switch {
		case isHashCommand(name):
			set("file.previewed") // the command reads the file content
			ev.Metadata["note"] = "ssh_cmd:" + name
			if !ok {
				failed("file.previewed")
			}
		case noopCommand(op.SSHCmd), name == "scp", name == "sftpgo-copy", name == "sftpgo-remove":
			// scp transfers and sftpgo-copy/-remove arrive as their own
			// upload, download, copy and delete actions.
			return nil, ErrNoEvent
		default:
			return fallback(op, t, "unknown_ssh_command"), nil
		}
	default:
		return fallback(op, t, "unknown_action"), nil
	}
	if ev.EventType == "" {
		return nil, fmt.Errorf("capture: no event type for action %q", op.Action)
	}
	return ev, nil
}

// Denied builds the security.access.denied event for a refused pre-hook.
func Denied(op Op, t Target, reason string) *audit.Event {
	ev := writer.NewEvent(writer.WithRequest(contextBackground, request(op, t)), "security.access.denied")
	ev.OccurredAt = op.TS.UTC()
	ev.Outcome, ev.FailureReason = audit.OutcomeDenied, reason
	if t.Proj != nil {
		ev.ClientID, ev.ProjectID, ev.ObjectType, ev.ObjectPath = t.Proj.ClientID, t.Proj.ID, "file", t.Rel
		ev.ObjectName = path.Base(t.Rel)
	}
	ev.Metadata = map[string]any{"protocol": string(t.Source), "reason": op.Action}
	return ev
}

func fallback(op Op, t Target, why string) *audit.Event {
	t.Source = orSource(t.Source, "sftp")
	ev := writer.NewEvent(writer.WithRequest(contextBackground, request(op, t)), FallbackType)
	ev.OccurredAt = op.TS.UTC()
	ev.Outcome, ev.FailureReason = audit.OutcomeUnknown, why
	d := fmt.Sprintf("%s %s", op.Action, cleanText(op.VPath, 400))
	if op.VTarget != "" {
		d += " -> " + cleanText(op.VTarget, 400)
	}
	ev.Metadata = map[string]any{"detail": d, "protocol": strings.ToLower(cleanText(op.Protocol, 16))}
	if t.Backfill {
		ev.Metadata["recovered"] = true
		ev.Metadata["note"] = "log_witness"
		ev.Source = "reconciler"
	}
	return ev
}

func orSource(s, d audit.Source) audit.Source {
	if s == "" {
		return d
	}
	return s
}

func setDefs(ev *audit.Event) {
	if d, ok := audit.Lookup(ev.EventType); ok {
		ev.Category, ev.Severity = d.Category, d.Severity
	}
}

func statusReason(s int) string {
	switch s {
	case 1:
		return ""
	case 2:
		return "transfer_error"
	case 3:
		return "quota_exceeded"
	}
	return fmt.Sprintf("status_%d", s)
}

func commandName(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return ""
	}
	return strings.ToLower(f[0])
}

func isHashCommand(n string) bool {
	switch n {
	case "md5sum", "sha1sum", "sha256sum", "sha384sum", "sha512sum":
		return true
	}
	return false
}

func noopCommand(cmd string) bool {
	switch commandName(cmd) {
	case "cd", "pwd":
		return true
	}
	return false
}

func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		return r
	}, s)
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}
