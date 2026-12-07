// SPDX-License-Identifier: AGPL-3.0-only

package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulmataruso/easyftp/internal/initcmd"
	"github.com/paulmataruso/easyftp/internal/platform/config"
)

// ApplyOptions configures PlanApply and Plan.Execute.
type ApplyOptions struct {
	Dir               string
	DeployDir         string
	Project           string
	AllowInsecureHTTP bool
	Runner            Runner
	Log               io.Writer
}

// Plan is the result of reading pending settings and re-rendering config.
type Plan struct {
	opts       ApplyOptions
	cp         *Compose
	Pending    bool // transport.pending_apply was true
	Current    *config.Config
	Desired    *config.Config
	NewEnv     []byte
	NewSFTPGo  []byte
	EnvDiff    string
	SFTPGoDiff string
	Changes    []string // human-readable setting changes
}

// Empty reports whether there is nothing to write or restart.
func (p *Plan) Empty() bool { return p.EnvDiff == "" && p.SFTPGoDiff == "" }

type transportDoc struct {
	TLSMode        *string   `json:"tls_mode"`
	PublicURL      *string   `json:"public_url"`
	TrustedProxies *[]string `json:"trusted_proxies"`
	PendingApply   bool      `json:"pending_apply"`
}

type portDoc struct {
	Enabled *bool `json:"enabled"`
	Port    *int  `json:"port"`
}

type protocolsDoc struct {
	SFTP *portDoc `json:"sftp"`
	FTP  *portDoc `json:"ftp"`
	FTPS *struct {
		portDoc
		PassiveMin *int    `json:"passive_port_min"`
		PassiveMax *int    `json:"passive_port_max"`
		PassiveIP  *string `json:"passive_ip"`
	} `json:"ftps"`
}

// PlanApply reads the pending settings from the database and computes the new
// configuration without writing anything.
func PlanApply(ctx context.Context, o ApplyOptions) (*Plan, error) {
	cp := &Compose{Dir: o.Dir, DeployDir: o.DeployDir, Project: o.Project, Runner: o.Runner}
	env, err := cp.Env()
	if err != nil {
		return nil, fmt.Errorf("read %s/.env (run `easyftp init` first): %w", o.Dir, err)
	}
	cur, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		return nil, err
	}
	db := cur.DBName
	out, err := cp.PSQL(ctx, db, "SELECT coalesce(json_object_agg(section, value), '{}'::json) FROM app.settings WHERE section IN ('transport','protocols')")
	if err != nil {
		return nil, fmt.Errorf("read settings (is the stack running?): %w", err)
	}
	p, err := BuildPlan(cur, env, out, o)
	if err != nil {
		return nil, err
	}
	p.cp = cp
	return p, nil
}

// BuildPlan is the pure part of PlanApply: settingsJSON is the object
// {"transport": {...}, "protocols": {...}} read from app.settings.
func BuildPlan(cur *config.Config, curEnv map[string]string, settingsJSON string, o ApplyOptions) (*Plan, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(settingsJSON), &raw); err != nil {
		return nil, fmt.Errorf("parse settings: %w", err)
	}
	var tr transportDoc
	var pr protocolsDoc
	if b, ok := raw["transport"]; ok {
		if err := json.Unmarshal(b, &tr); err != nil {
			return nil, fmt.Errorf("transport settings: %w", err)
		}
	}
	if b, ok := raw["protocols"]; ok {
		if err := json.Unmarshal(b, &pr); err != nil {
			return nil, fmt.Errorf("protocols settings: %w", err)
		}
	}
	want := *cur
	want.TrustedProxies = append([]string(nil), cur.TrustedProxies...)
	var changes []string
	note := func(what string, from, to any) {
		if fmt.Sprint(from) != fmt.Sprint(to) {
			changes = append(changes, fmt.Sprintf("%s: %v -> %v", what, from, to))
		}
	}

	if tr.TLSMode != nil && *tr.TLSMode != "" {
		mode := strings.ToLower(*tr.TLSMode)
		note("tls mode", cur.TLSMode, mode)
		if mode != cur.TLSMode && !(tr.PublicURL != nil && *tr.PublicURL != "") {
			want.PublicURL = "" // re-derive scheme and port for the new mode
		}
		want.TLSMode = mode
	}
	if tr.PublicURL != nil && *tr.PublicURL != "" {
		want.PublicURL = strings.TrimRight(*tr.PublicURL, "/")
		note("public url", cur.PublicURL, want.PublicURL)
	}
	if tr.TrustedProxies != nil {
		want.TrustedProxies = *tr.TrustedProxies
		note("trusted proxies", strings.Join(cur.TrustedProxies, ","), strings.Join(want.TrustedProxies, ","))
	}
	if s := pr.SFTP; s != nil && s.Port != nil && *s.Port > 0 {
		want.SFTPPort = *s.Port
		note("sftp port", cur.SFTPPort, want.SFTPPort)
	}
	if f := pr.FTP; f != nil {
		if f.Enabled != nil && *f.Enabled {
			want.FTPEnabled = true
		}
		if f.Port != nil && *f.Port > 0 {
			want.FTPPort = *f.Port
		}
	}
	if f := pr.FTPS; f != nil {
		if f.Enabled != nil {
			want.FTPEnabled = *f.Enabled || (pr.FTP != nil && pr.FTP.Enabled != nil && *pr.FTP.Enabled)
		}
		if f.Port != nil && *f.Port > 0 {
			want.FTPPort = *f.Port
		}
		if f.PassiveMin != nil && *f.PassiveMin > 0 {
			want.FTPPassiveMin = *f.PassiveMin
		}
		if f.PassiveMax != nil && *f.PassiveMax > 0 {
			want.FTPPassiveMax = *f.PassiveMax
		}
		if f.PassiveIP != nil {
			want.FTPPassiveIP = *f.PassiveIP
		}
	}
	note("ftp enabled", cur.FTPEnabled, want.FTPEnabled)
	note("ftp port", cur.FTPPort, want.FTPPort)
	note("ftp passive range", fmt.Sprintf("%d-%d", cur.FTPPassiveMin, cur.FTPPassiveMax), fmt.Sprintf("%d-%d", want.FTPPassiveMin, want.FTPPassiveMax))
	note("ftp passive ip", cur.FTPPassiveIP, want.FTPPassiveIP)

	if want.TLSMode == config.TLSHTTP && !want.AllowInsecure {
		if !o.AllowInsecureHTTP {
			return nil, &config.Error{Msg: "refusing to switch to http mode: it sends credentials and files in cleartext. " +
				"Re-run with --allow-insecure-http (sets EASYFTP_ALLOW_INSECURE_HTTP=true) if this is a trusted LAN or VPN"}
		}
		want.AllowInsecure = true
		changes = append(changes, "allow insecure http: false -> true (explicit --allow-insecure-http)")
	}
	if err := want.Validate(); err != nil {
		return nil, err
	}
	note("public url (effective)", cur.PublicURL, want.PublicURL)

	newEnv := initcmd.RenderEnv(&want, o.Dir)
	newSG, err := initcmd.RenderSFTPGoConfig(&want)
	if err != nil {
		return nil, err
	}
	p := &Plan{opts: o, Pending: tr.PendingApply, Current: cur, Desired: &want, NewEnv: newEnv, NewSFTPGo: newSG, Changes: dedupe(changes)}
	oldEnv, _ := os.ReadFile(filepath.Join(o.Dir, ".env"))
	oldSG, _ := os.ReadFile(filepath.Join(want.ConfigDir, "sftpgo", "sftpgo.json"))
	p.EnvDiff = Diff(".env", string(oldEnv), string(newEnv))
	p.SFTPGoDiff = Diff("config/sftpgo/sftpgo.json", string(oldSG), string(newSG))
	return p, nil
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// Execute writes the rendered files, restarts the affected services and
// clears pending_apply.
func (p *Plan) Execute(ctx context.Context) error {
	logf := func(f string, a ...any) {
		if p.opts.Log != nil {
			fmt.Fprintf(p.opts.Log, f+"\n", a...)
		}
	}
	if p.SFTPGoDiff != "" {
		path := filepath.Join(p.Desired.ConfigDir, "sftpgo", "sftpgo.json")
		if err := writeAtomic(path, p.NewSFTPGo, 0o440, 0, p.Desired.GID); err != nil {
			return err
		}
		logf("wrote %s", path)
	}
	if p.EnvDiff != "" {
		path := filepath.Join(p.opts.Dir, ".env")
		if err := writeAtomic(path, p.NewEnv, 0o644, 0, p.Desired.GID); err != nil {
			return err
		}
		logf("wrote %s", path)
	}
	newEnv := parseEnv(p.NewEnv)
	if !p.Empty() {
		logf("recreating services whose configuration changed")
		if err := p.cp.DoEnv(ctx, newEnv, nil, nil, "up", "-d", "--remove-orphans"); err != nil {
			return err
		}
		if p.SFTPGoDiff != "" {
			logf("restarting sftpgo to load the new config")
			if err := p.cp.DoEnv(ctx, newEnv, nil, nil, "restart", "sftpgo"); err != nil {
				return err
			}
		}
	}
	if p.Pending {
		// Direct write: the app role cannot clear this read-only flag.
		db := p.Desired.DBName
		_, err := p.cp.PSQL(ctx, db, "UPDATE app.settings SET value = jsonb_set(value, '{pending_apply}', 'false'::jsonb) WHERE section = 'transport'")
		if err != nil {
			return fmt.Errorf("settings applied but pending_apply could not be cleared: %w", err)
		}
		logf("pending_apply cleared")
	}
	return nil
}

func parseEnv(b []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

func writeAtomic(path string, data []byte, mode os.FileMode, uid, gid int) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, bytes.NewReader(data)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	_ = os.Chown(tmp.Name(), uid, gid) // best effort: only root can
	return os.Rename(tmp.Name(), path)
}
