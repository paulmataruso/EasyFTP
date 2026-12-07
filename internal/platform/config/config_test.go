// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.TLSMode != TLSAcme || c.HTTPPort != 80 || c.HTTPSPort != 443 || c.SFTPPort != 2222 ||
		c.UID != 1000 || c.DBHost != "postgres" || c.SecretsDir != "/config/secrets" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestParseErrors(t *testing.T) {
	_, err := Load(env(map[string]string{"EASYFTP_HTTP_PORT": "abc", "EASYFTP_FTP_ENABLED": "maybe"}))
	if !IsConfigError(err) || !strings.Contains(err.Error(), "EASYFTP_HTTP_PORT") {
		t.Fatalf("want config error naming the variable, got %v", err)
	}
}

func TestHTTPModeRequiresOptIn(t *testing.T) {
	m := map[string]string{"EASYFTP_TLS_MODE": "http", "EASYFTP_PUBLIC_HOSTNAME": "10.0.0.5"}
	c, _ := Load(env(m))
	err := c.Validate()
	if !IsConfigError(err) || !strings.Contains(err.Error(), "EASYFTP_ALLOW_INSECURE_HTTP") {
		t.Fatalf("want fatal config error, got %v", err)
	}
	m["EASYFTP_ALLOW_INSECURE_HTTP"] = "true"
	c, _ = Load(env(m))
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownMode(t *testing.T) {
	c, _ := Load(env(map[string]string{"EASYFTP_TLS_MODE": "bogus", "EASYFTP_PUBLIC_HOSTNAME": "x"}))
	if err := c.Validate(); !IsConfigError(err) {
		t.Fatalf("want config error, got %v", err)
	}
}

func TestPublicURLDerivation(t *testing.T) {
	cases := []struct {
		mode, host string
		http, tls  int
		want       string
	}{
		{TLSAcme, "files.example.com", 80, 443, "https://files.example.com"},
		{TLSSelfSigned, "192.168.1.50", 80, 8443, "https://192.168.1.50:8443"},
		{TLSHTTP, "192.168.1.50", 8080, 443, "http://192.168.1.50:8080"},
		{TLSHTTP, "nas.lan", 80, 443, "http://nas.lan"},
		{TLSExternal, "fe80::1", 80, 443, "https://[fe80::1]"},
	}
	for _, tc := range cases {
		if got := DerivePublicURL(tc.mode, tc.host, tc.http, tc.tls); got != tc.want {
			t.Errorf("%s %s: got %s want %s", tc.mode, tc.host, got, tc.want)
		}
	}
}

func TestValidateFillsPublicURL(t *testing.T) {
	c, _ := Load(env(map[string]string{"EASYFTP_TLS_MODE": "http", "EASYFTP_ALLOW_INSECURE_HTTP": "true",
		"EASYFTP_PUBLIC_HOSTNAME": "10.1.1.1", "EASYFTP_HTTP_PORT": "8080"}))
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "http://10.1.1.1:8080" {
		t.Fatalf("got %s", c.PublicURL)
	}
}

func TestAcmeNeedsHostname(t *testing.T) {
	c, _ := Load(env(nil))
	if err := c.Validate(); !IsConfigError(err) {
		t.Fatalf("want error, got %v", err)
	}
}

func TestReadSecret(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("  value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty"), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, err := ReadSecret(dir, "a"); err != nil || v != "value" {
		t.Fatalf("got %q %v", v, err)
	}
	if _, err := ReadSecret(dir, "empty"); err == nil {
		t.Fatal("want error for empty secret")
	}
	if _, err := ReadSecret(dir, "../a"); err == nil {
		t.Fatal("want error for path traversal")
	}
	if _, err := ReadSecret(dir, "missing"); err == nil {
		t.Fatal("want error for missing secret")
	}
}

func TestTrustedProxiesSeparators(t *testing.T) {
	for _, v := range []string{"10.0.0.0/8 192.168.1.5", "10.0.0.0/8,192.168.1.5", " 10.0.0.0/8 ,  192.168.1.5 "} {
		c, err := Load(env(map[string]string{"EASYFTP_TRUSTED_PROXIES": v}))
		if err != nil {
			t.Fatal(err)
		}
		if len(c.TrustedProxies) != 2 || c.TrustedProxies[0] != "10.0.0.0/8" || c.TrustedProxies[1] != "192.168.1.5" {
			t.Fatalf("%q -> %q", v, c.TrustedProxies)
		}
	}
}
