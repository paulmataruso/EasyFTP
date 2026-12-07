// SPDX-License-Identifier: AGPL-3.0-only

// Package capture turns SFTPGo operations (action hook payloads and witness
// log lines) into audit events. It is shared by the hook handlers and the log
// witness so both produce the same event, and the same dedupe key, for the same
// operation (audit-system.md section 4.4 and 7).
package capture

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// SFTPGo action names the hook is configured for (initcmd sftpgo.json).
const (
	ActPreUpload   = "pre-upload"
	ActUpload      = "upload"
	ActPreDownload = "pre-download"
	ActDownload    = "download"
	ActPreDelete   = "pre-delete"
	ActDelete      = "delete"
	ActRename      = "rename"
	ActMkdir       = "mkdir"
	ActRmdir       = "rmdir"
	ActCopy        = "copy"
	ActSSHCmd      = "ssh_cmd"
)

// Op is one SFTPGo operation, from a hook payload or a log line.
type Op struct {
	Action    string
	Username  string
	FSPath    string // real path, /srv/data/projects/<storage key>/files/...
	FSTarget  string
	VPath     string // virtual path as the client sees it
	VTarget   string
	SSHCmd    string
	Protocol  string // SFTPGo name: SFTP, SSH, SCP, FTP, DAV
	IP        string
	SessionID string
	Size      int64 // file_size / size_bytes (bytes sent or received)
	Status    int   // hook status; 1 is success. Always 1 for log lines.
	ElapsedMS int64
	TS        time.Time // SFTPGo's own time of the operation
	HookNS    int64     // exact hook timestamp, identifies a hook retry
	LogPos    string    // "inode:offset" for log lines
	Encrypted *bool     // log login lines: TLS state
	// Recovered marks an operation reconstructed by the transfer reconciler.
	Recovered bool
}

// FromLog reports whether the op was read from the witness log.
func (o Op) FromLog() bool { return o.LogPos != "" }

// hookPayload is SFTPGo's action hook body (spike evidence q2, real v2.7.6).
type hookPayload struct {
	Action        string `json:"action"`
	Username      string `json:"username"`
	Path          string `json:"path"`
	TargetPath    string `json:"target_path"`
	VirtualPath   string `json:"virtual_path"`
	VirtualTarget string `json:"virtual_target_path"`
	SSHCmd        string `json:"ssh_cmd"`
	FileSize      int64  `json:"file_size"`
	Elapsed       int64  `json:"elapsed"`
	Status        int    `json:"status"`
	Protocol      string `json:"protocol"`
	IP            string `json:"ip"`
	SessionID     string `json:"session_id"`
	Timestamp     int64  `json:"timestamp"`
}

// ErrBadTimestamp means the hook payload carried a timestamp outside the years 2000..9999.
var ErrBadTimestamp = errors.New("capture: hook timestamp out of range")

// ParseHook decodes an action hook body.
func ParseHook(b []byte) (Op, error) {
	var p hookPayload
	if err := json.Unmarshal(b, &p); err != nil {
		return Op{}, err
	}
	o := Op{Action: p.Action, Username: p.Username, FSPath: p.Path, FSTarget: p.TargetPath, VPath: p.VirtualPath,
		VTarget: p.VirtualTarget, SSHCmd: p.SSHCmd, Protocol: p.Protocol, IP: cleanIP(p.IP), SessionID: p.SessionID,
		Size: p.FileSize, Status: p.Status, ElapsedMS: p.Elapsed, HookNS: p.Timestamp}
	if p.Timestamp > 0 {
		o.TS = time.Unix(0, p.Timestamp).UTC()
		// The audit schema accepts years 2000..9999; a timestamp outside it is a malformed
		// payload (a client error the hook answers with 400), not a transient failure SFTPGo
		// would retry against a 503.
		if y := o.TS.Year(); y < 2000 || y > 9999 {
			return Op{}, ErrBadTimestamp
		}
	} else {
		o.TS = time.Now().UTC()
	}
	return o, nil
}

// logLine is the subset of an SFTPGo JSON log line the witness needs.
type logLine struct {
	Level      string `json:"level"`
	Time       string `json:"time"`
	Sender     string `json:"sender"`
	Username   string `json:"username"`
	IPField    string `json:"ip"`
	RemoteAddr string `json:"remote_addr"`
	FilePath   string `json:"file_path"`
	TargetPath string `json:"target_path"`
	VPath      string `json:"virtual_path"`
	VTarget    string `json:"virtual_target_path"`
	SizeBytes  int64  `json:"size_bytes"`
	Size       int64  `json:"size"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	Elapsed    int64  `json:"elapsed"`
	SSHCommand string `json:"ssh_command"`
	ConnID     string `json:"connection_id"`
	Protocol   string `json:"protocol"`
	Method     string `json:"method"`
	Encrypted  *bool  `json:"encrypted"`
}

// LogKind classifies a witness log line.
type LogKind int

const (
	LogIgnore LogKind = iota
	LogOperation
	LogLogin
)

var senderAction = map[string]string{
	"Upload": ActUpload, "Download": ActDownload, "Remove": ActDelete, "Rename": ActRename,
	"Mkdir": ActMkdir, "Rmdir": ActRmdir, "Copy": ActCopy, "SSHCommand": ActSSHCmd,
}

// ParseLogLine decodes one SFTPGo log line. Only info-level operation lines
// (Upload, Download, Remove, Rename, Mkdir, Rmdir, Copy, SSHCommand) and login
// lines are relevant; everything else is LogIgnore. pos is the "inode:offset"
// of the line; the line time is appended to make the position unique.
func ParseLogLine(line []byte, pos string) (Op, LogKind, error) {
	var l logLine
	if err := json.Unmarshal(line, &l); err != nil {
		return Op{}, LogIgnore, err
	}
	if l.Level != "info" {
		return Op{}, LogIgnore, nil
	}
	ts, err := parseLogTime(l.Time)
	if err != nil {
		return Op{}, LogIgnore, err
	}
	// The line's own time joins the position, so a log truncated or replaced
	// under the same inode never reuses a position.
	pos = pos + ":" + strconv.FormatInt(ts.UnixMilli(), 10)
	if l.Sender == "login" {
		return Op{Username: l.Username, IP: cleanIP(l.IPField), Protocol: l.Protocol, SessionID: l.ConnID,
			TS: ts, LogPos: pos, Status: 1, Encrypted: l.Encrypted}, LogLogin, nil
	}
	act, ok := senderAction[l.Sender]
	if !ok {
		return Op{}, LogIgnore, nil
	}
	o := Op{Action: act, Username: l.Username, FSPath: l.FilePath, FSTarget: l.TargetPath, VPath: l.VPath, VTarget: l.VTarget,
		SSHCmd: l.SSHCommand, Protocol: l.Protocol, IP: cleanIP(l.RemoteAddr), SessionID: l.ConnID, Status: 1, TS: ts, LogPos: pos}
	switch act {
	case ActUpload, ActDownload:
		o.Size, o.ElapsedMS = l.SizeBytes, l.ElapsedMS
	default:
		if l.Size > 0 {
			o.Size = l.Size
		}
		o.ElapsedMS = l.Elapsed
	}
	return o, LogOperation, nil
}

func parseLogTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02T15:04:05.000", "2006-01-02T15:04:05.000000", time.RFC3339Nano} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errBadTime
}

type captureErr string

func (e captureErr) Error() string { return string(e) }

const errBadTime captureErr = "capture: unparsable log time"

func cleanIP(s string) string {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone("").String()
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone("").String()
	}
	return ""
}

// BaseKey is the time-free identity of an operation. A hook payload and the log
// line of the same operation have the same key; hook and log disagree on the
// timestamp by a few milliseconds, so the pairing within one key is by time
// proximity (see Recorder). The key never includes sizes, which can differ.
func (o Op) BaseKey() string {
	h := sha256.New()
	for _, s := range []string{o.Action, o.SessionID, o.Username, o.FSPath, o.FSTarget} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Witnessed reports whether the log records this action (the post-actions).
// pre-* hooks leave no log line.
func Witnessed(action string) bool {
	switch action {
	case ActUpload, ActDownload, ActDelete, ActRename, ActMkdir, ActRmdir, ActCopy, ActSSHCmd:
		return true
	}
	return false
}
