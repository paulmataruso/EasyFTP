// SPDX-License-Identifier: AGPL-3.0-only

package initcmd

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/sftpgo/bootstrap"
	"github.com/paulmataruso/easyftp/internal/sftpgo/capture"
)

func opts(dir string) Options {
	return Options{Dir: dir, TLSMode: "http", Hostname: "192.168.1.50", AllowInsecure: true,
		HTTPPort: 8080, UID: os.Getuid(), GID: os.Getgid()}
}

func read(t *testing.T, p ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunCreatesEverything(t *testing.T) {
	dir := t.TempDir()
	res, err := Run(opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"data/projects", "data/staging/sftpgo-tmp", "data/homes/empty", "config/sftpgo/keys",
		"config/tls", "postgres", "logs/sftpgo", "backups", "audit-archive"} {
		if st, err := os.Stat(filepath.Join(dir, p)); err != nil || !st.IsDir() {
			t.Errorf("missing dir %s", p)
		}
	}
	if st, _ := os.Stat(filepath.Join(dir, "postgres")); st.Mode().Perm() != 0o700 {
		t.Errorf("postgres mode %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(filepath.Join(dir, "data/homes/empty")); st.Mode().Perm() != 0o550 {
		t.Errorf("empty home mode %v", st.Mode().Perm())
	}
	for _, name := range config.SecretNames {
		p := filepath.Join(dir, "config/secrets", name)
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0o440 {
			t.Fatalf("secret %s: %v %v", name, err, st)
		}
		if name == config.SecretSFTPGoAPIKey {
			if _, _, err := bootstrap.ParseKey(read(t, p)); err != nil {
				t.Errorf("sftpgo_api_key: %v", err)
			}
		} else if name != config.SecretAuditSignature {
			if v := read(t, p); len(v) != 43 || strings.ContainsAny(v, "+/= \n") {
				t.Errorf("secret %s not 256-bit base64url: %q", name, v)
			}
		}
	}
	blk, _ := pem.Decode([]byte(read(t, dir, "config/secrets/audit_signing_key")))
	if blk == nil || blk.Type != "PRIVATE KEY" {
		t.Fatal("audit_signing_key is not PKCS8 PEM")
	}
	if _, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"id_ed25519", "id_ecdsa", "id_ed25519.pub", "id_ecdsa.pub"} {
		if _, err := os.Stat(filepath.Join(dir, "config/sftpgo/keys", f)); err != nil {
			t.Error(err)
		}
	}
	cb, _ := pem.Decode([]byte(read(t, dir, "config/tls/cert.pem")))
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || cert.Subject.CommonName != "192.168.1.50" || len(cert.IPAddresses) != 1 {
		t.Fatalf("bad cert: %v %v", cert, err)
	}
	env := read(t, dir, ".env")
	for _, want := range []string{"EASYFTP_TLS_MODE=http", "EASYFTP_ALLOW_INSECURE_HTTP=true",
		"EASYFTP_PUBLIC_URL=http://192.168.1.50:8080", "EASYFTP_HTTP_PORT=8080", "EASYFTP_DATA_ROOT=" + dir + "/data"} {
		if !strings.Contains(env, want) {
			t.Errorf(".env missing %s", want)
		}
	}
	for _, name := range config.SecretNames {
		if v := read(t, dir, "config/secrets", name); !strings.HasPrefix(v, "-----") && strings.Contains(env, v) {
			t.Errorf(".env contains secret %s", name)
		}
	}
	var sg map[string]any
	if err := json.Unmarshal([]byte(read(t, dir, "config/sftpgo/sftpgo.json")), &sg); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) == 0 {
		t.Fatal("no summary items")
	}
	// SFTPGo is provisioned from the load file; no default admin, provider events go to the hook.
	dp := sg["data_provider"].(map[string]any)
	if dp["create_default_admin"] != false {
		t.Error("create_default_admin must be false")
	}
	if a, _ := dp["actions"].(map[string]any); a == nil || a["hook"] != "http://app:8081/internal/sftpgo/provider" || len(a["execute_for"].([]any)) == 0 {
		t.Errorf("data_provider.actions = %v", dp["actions"])
	}
	key := read(t, dir, "config/secrets/sftpgo_api_key")
	dump := read(t, dir, "config/sftpgo/bootstrap.json")
	_, secret, _ := bootstrap.ParseKey(key)
	if strings.Contains(dump, secret) || !strings.Contains(dump, `"easyftp-svc"`) {
		t.Error("bootstrap.json must name easyftp-svc and must not contain the key")
	}
	if st, err := os.Stat(filepath.Join(dir, "config/sftpgo/bootstrap.json")); err != nil || st.Mode().Perm() != 0o440 {
		t.Errorf("bootstrap.json: %v %v", st, err)
	}
}

func TestLegacyAPIKeyIsReplaced(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	kp := filepath.Join(dir, "config/secrets/sftpgo_api_key")
	dp := filepath.Join(dir, "config/sftpgo/bootstrap.json")
	oldDump := read(t, dp)
	if err := os.Chmod(kp, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kp, []byte("AIPUF1pTSlh8cksZ9GBOgXawwwDsUppYSdy4cwIumgn"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bootstrap.ParseKey(read(t, kp)); err != nil {
		t.Errorf("key not replaced: %v", err)
	}
	if read(t, dp) == oldDump {
		t.Error("bootstrap.json not re-rendered for the new key")
	}
	if st, _ := os.Stat(kp); st.Mode().Perm() != 0o440 {
		t.Errorf("key mode %v", st.Mode().Perm())
	}
}

func TestRunIsIdempotentAndForceOverwrites(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	snap := func() map[string]string {
		m := map[string]string{}
		for _, p := range []string{"config/secrets/db_app_password", "config/secrets/audit_signing_key",
			"config/sftpgo/keys/id_ed25519", "config/sftpgo/keys/id_ecdsa", "config/tls/key.pem", "config/tls/cert.pem",
			"config/sftpgo/sftpgo.json", "config/secrets/sftpgo_api_key", "config/sftpgo/bootstrap.json", ".env"} {
			m[p] = read(t, dir, p)
		}
		return m
	}
	before := snap()
	res, err := Run(opts(dir))
	if err != nil {
		t.Fatal(err)
	}
	for p, v := range snap() {
		if before[p] != v {
			t.Errorf("%s changed on re-run", p)
		}
	}
	for _, it := range res.Items {
		if it.Kind != "dir" && it.Action != "kept" {
			t.Errorf("%s: %s on re-run", it.Path, it.Action)
		}
	}
	f := opts(dir)
	f.Force = true
	res, err = Run(f)
	if err != nil {
		t.Fatal(err)
	}
	after := snap()
	for _, p := range []string{"config/secrets/db_app_password", "config/sftpgo/keys/id_ed25519", "config/tls/key.pem"} {
		if before[p] == after[p] {
			t.Errorf("%s not regenerated by --force", p)
		}
	}
	if len(res.Warnings) == 0 {
		t.Error("expected a --force warning")
	}
}

func TestRejectsInsecureHTTPWithoutFlag(t *testing.T) {
	o := opts(t.TempDir())
	o.AllowInsecure = false
	if _, err := Run(o); !config.IsConfigError(err) {
		t.Fatalf("want config error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "config")); err == nil {
		t.Error("nothing should be created on a rejected config")
	}
}

func TestHostnameFromURLAndIPv6SAN(t *testing.T) {
	o := Options{Dir: t.TempDir(), TLSMode: "selfsigned", PublicURL: "https://files.example.com:8443",
		UID: os.Getuid(), GID: os.Getgid()}
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	cb, _ := pem.Decode([]byte(read(t, o.Dir, "config/tls/cert.pem")))
	cert, _ := x509.ParseCertificate(cb.Bytes)
	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != "files.example.com" {
		t.Fatalf("SAN %v", cert.DNSNames)
	}
}

// at walks a decoded JSON document by keys and array indexes.
func at(t *testing.T, doc any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := doc.(map[string]any)
			if !ok {
				t.Fatalf("not an object at %q", k)
			}
			doc = m[k]
		case int:
			a, ok := doc.([]any)
			if !ok || k >= len(a) {
				t.Fatalf("bad index %d", k)
			}
			doc = a[k]
		}
	}
	return doc
}

func TestRenderSFTPGo(t *testing.T) {
	base := sftpgoParams{HookBase: "http://app:8081/internal/sftpgo", HookSecret: `se"cret`, DBHost: "postgres",
		DBPort: 5432, DBName: "sftpgo", DBPassword: "pw", PassiveMin: 50000, PassiveMax: 50049}
	render := func(p sftpgoParams) any {
		b, err := RenderSFTPGo(p)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	d := render(base)
	checks := map[string]struct{ got, want any }{
		"upload_mode":  {at(t, d, "common", "upload_mode"), 1.0},
		"temp_path":    {at(t, d, "common", "temp_path"), "/data/staging/sftpgo-tmp"},
		"action hook":  {at(t, d, "common", "actions", "hook"), "http://app:8081/internal/sftpgo/action"},
		"connect":      {at(t, d, "common", "post_connect_hook"), "http://app:8081/internal/sftpgo/connect"},
		"disconnect":   {at(t, d, "common", "post_disconnect_hook"), "http://app:8081/internal/sftpgo/disconnect"},
		"retry_max":    {at(t, d, "http", "retry_max"), 3.0},
		"header key":   {at(t, d, "http", "headers", 0, "key"), "X-EasyFTP-Hook-Secret"},
		"header value": {at(t, d, "http", "headers", 0, "value"), `se"cret`},
		"driver":       {at(t, d, "data_provider", "driver"), "postgresql"},
		"db name":      {at(t, d, "data_provider", "name"), "sftpgo"},
		"db user":      {at(t, d, "data_provider", "username"), "sftpgo"},
		"scope":        {at(t, d, "data_provider", "external_auth_scope"), 5.0},
		"auth hook":    {at(t, d, "data_provider", "external_auth_hook"), "http://app:8081/internal/sftpgo/auth"},
		"sftp port":    {at(t, d, "sftpd", "bindings", 0, "port"), 2022.0},
		"dav port":     {at(t, d, "webdavd", "bindings", 0, "port"), 8090.0},
		"dav prefix":   {at(t, d, "webdavd", "bindings", 0, "prefix"), "/dav"},
		"ftp disabled": {at(t, d, "ftpd", "bindings", 0, "port"), 0.0},
		"web admin":    {at(t, d, "httpd", "bindings", 0, "enable_web_admin"), false},
		"web client":   {at(t, d, "httpd", "bindings", 0, "enable_web_client"), false},
		"rest api":     {at(t, d, "httpd", "bindings", 0, "enable_rest_api"), true},
		"rest port":    {at(t, d, "httpd", "bindings", 0, "port"), 8080.0},
	}
	for name, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: got %v want %v", name, c.got, c.want)
		}
	}
	if at(t, d, "http", "timeout").(float64) < 60 {
		t.Error("hook timeout below 60s")
	}
	base.FTPEnabled = true
	d = render(base)
	if at(t, d, "ftpd", "bindings", 0, "port") != 21.0 || at(t, d, "ftpd", "bindings", 0, "tls_mode") != 1.0 ||
		at(t, d, "ftpd", "certificate_file") != "/config/tls/cert.pem" {
		t.Errorf("ftp enabled render wrong: %v", at(t, d, "ftpd"))
	}
}

func TestAcmeRequiresEmail(t *testing.T) {
	o := Options{Dir: t.TempDir(), TLSMode: "acme", Hostname: "files.example.com", UID: os.Getuid(), GID: os.Getgid()}
	if _, err := Run(o); !config.IsConfigError(err) || !strings.Contains(err.Error(), "--acme-email") {
		t.Fatalf("got %v", err)
	}
	o.ACMEEmail = "ops@example.com"
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, o.Dir, ".env"), "EASYFTP_ACME_EMAIL=ops@example.com") {
		t.Error(".env missing ACME email")
	}
}

// The rendered sftpgo.json must enable exactly the SFTPGo actions the audit
// capture handles: no action without an event mapping, none unhandled.
func TestSFTPGoHooksMatchCapture(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	var sg struct {
		Common struct {
			Actions struct {
				ExecuteOn   []string `json:"execute_on"`
				ExecuteSync []string `json:"execute_sync"`
				Hook        string   `json:"hook"`
			} `json:"actions"`
			Connect    string `json:"post_connect_hook"`
			Disconnect string `json:"post_disconnect_hook"`
		} `json:"common"`
	}
	if err := json.Unmarshal([]byte(read(t, dir, "config/sftpgo/sftpgo.json")), &sg); err != nil {
		t.Fatal(err)
	}
	same := func(name string, got, want []string) {
		t.Helper()
		g, w := append([]string(nil), got...), append([]string(nil), want...)
		sort.Strings(g)
		sort.Strings(w)
		if strings.Join(g, ",") != strings.Join(w, ",") {
			t.Errorf("%s = %v, want %v", name, g, w)
		}
	}
	same("execute_on", sg.Common.Actions.ExecuteOn, capture.EnabledActions())
	same("execute_sync", sg.Common.Actions.ExecuteSync, capture.SyncActions())
	for _, a := range sg.Common.Actions.ExecuteOn {
		if len(capture.ActionTypes[a]) == 0 {
			t.Errorf("action %s has no audit event type", a)
		}
	}
	if !strings.HasSuffix(sg.Common.Actions.Hook, "/internal/sftpgo/action") &&
		!strings.HasSuffix(sg.Common.Actions.Hook, "/action") {
		t.Errorf("action hook url %q", sg.Common.Actions.Hook)
	}
	if !strings.HasSuffix(sg.Common.Connect, "/connect") || !strings.HasSuffix(sg.Common.Disconnect, "/disconnect") {
		t.Errorf("connect/disconnect hooks: %q %q", sg.Common.Connect, sg.Common.Disconnect)
	}
}

func TestEnvRendersPublicPortsAndTrustedProxies(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir)
	o.SFTPPort, o.FTPPort, o.FTPSImplicit = 12300, 2121, 990
	o.TrustedProxies = []string{"10.0.0.0/8", "192.168.1.5"}
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	env := read(t, dir, ".env")
	for _, want := range []string{"EASYFTP_SFTP_PORT=12300", "EASYFTP_FTP_PORT=2121", "EASYFTP_FTPS_IMPLICIT_PORT=990",
		"EASYFTP_TRUSTED_PROXIES=10.0.0.0/8 192.168.1.5"} {
		if !strings.Contains(env, want) {
			t.Errorf(".env lacks %s:\n%s", want, env)
		}
	}
}

func TestEnvClamAV(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir)
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	if env := read(t, dir, ".env"); !strings.Contains(env, "EASYFTP_CLAMAV_ENABLED=false") || strings.Contains(env, "COMPOSE_PROFILES") {
		t.Fatalf("default: antivirus must be off and no compose profile:\n%s", env)
	}
	dir = t.TempDir()
	o = opts(dir)
	o.ClamAVEnabled = true
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	env := read(t, dir, ".env")
	for _, want := range []string{"EASYFTP_CLAMAV_ENABLED=true", "COMPOSE_PROFILES=av"} {
		if !strings.Contains(env, want) {
			t.Errorf(".env lacks %s:\n%s", want, env)
		}
	}
}

// An install made before a secret existed gets it on the next run; nothing else changes.
func TestRerunCreatesMissingSecret(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	before := read(t, dir, "config/secrets/session_key")
	p := filepath.Join(dir, "config/secrets", config.SecretOfficeJWT)
	if err := os.Rename(p, p+".gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(opts(dir)); err != nil {
		t.Fatal(err)
	}
	if v := read(t, p); len(v) != 43 {
		t.Errorf("secret not recreated: %d bytes", len(v))
	}
	if read(t, dir, "config/secrets/session_key") != before {
		t.Error("session_key changed on re-run")
	}
}
