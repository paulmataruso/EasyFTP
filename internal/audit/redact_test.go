// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const pemKey = "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIFAKEKEYMATERIALFAKEKEYMATERIALFAKEKEYMA\n-----END PRIVATE KEY-----"

var secretCorpus = []string{
	"hunter2-S3CRET", "sup3rsecretvalue", "tok_live_abcdef0123456789", "AKIAIOSFODNN7EXAMPLE",
	"ghp_abcdefghijklmnopqrstuvwxyz0123456789", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig_nature-xyz",
	"FAKEKEYMATERIALFAKEKEYMATERIAL", "cookieValue123456", "xoxb-1234567890-abcdefghij", "pa55w0rd!!",
}

func TestRedactDenyKeys(t *testing.T) {
	in := map[string]any{
		"password": "hunter2-S3CRET", "Password": "hunter2-S3CRET", "new_password": "hunter2-S3CRET", "passwordHash": "hunter2-S3CRET",
		"token": "tok_live_abcdef0123456789", "access_token": "tok_live_abcdef0123456789", "share_token": "tok_live_abcdef0123456789",
		"secret": "sup3rsecretvalue", "secret_enc": "sup3rsecretvalue", "client_secret": "sup3rsecretvalue",
		"cookie": "cookieValue123456", "Set-Cookie": "cookieValue123456", "authorization": "Bearer xyz", "Authorization": "x",
		"api_key": "sup3rsecretvalue", "apiKey": "sup3rsecretvalue", "private_key": pemKey, "ssh_key": "x",
		"session_token": "x", "session_cookie": "x", "sessionSecret": "x", "session": "x",
		"totp": "123456", "otp_code": "123456", "pwd": "x", "smtp_password": "x", "TOKEN_HASH": "x",
		"nested": map[string]any{"deep": []any{map[string]any{"password": "hunter2-S3CRET"}}},
	}
	out, err := RedactMap(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	for _, s := range append(secretCorpus, "123456", "Bearer xyz") {
		if strings.Contains(string(b), s) {
			t.Errorf("%q survived: %s", s, b)
		}
	}
	for k := range in {
		if k == "nested" {
			continue
		}
		if out[k] != Redacted {
			t.Errorf("%s -> %v", k, out[k])
		}
	}
	if in["password"] != "hunter2-S3CRET" {
		t.Error("input mutated")
	}
}

func TestRedactKeepsBenign(t *testing.T) {
	in := map[string]any{
		"session_ref": "abc123", "session_id": "abc123", "footprint": "fp", "bytes": json.Number("5"), "name": "report.pdf",
		"changed": true, "path": "a/b/c", "ok": nil, "list": []any{"x", 1},
		"password": true, "api_key": "changed", "smtp_password": ChangedMask, "token": nil, // expressions of change, not values
	}
	out, _ := RedactMap(in)
	for _, k := range []string{"session_ref", "session_id", "footprint", "name", "changed", "path", "ok"} {
		if !reflect.DeepEqual(out[k], in[k]) && k != "ok" {
			t.Errorf("%s altered: %v", k, out[k])
		}
	}
	if out["password"] != true || out["api_key"] != "changed" || out["smtp_password"] != ChangedMask || out["token"] != nil {
		t.Errorf("change markers dropped: %v", out)
	}
	// but a booleans-only exception must not admit other strings
	o2, _ := RedactMap(map[string]any{"password": "changed-my-mind-hunter2"})
	if o2["password"] != Redacted {
		t.Error("string under secret key survived")
	}
}

func TestRedactStringPatterns(t *testing.T) {
	cases := []struct{ in, secret string }{
		{"login failed password=hunter2-S3CRET for bob", "hunter2-S3CRET"},
		{`{"password": "hunter2-S3CRET"}`, "hunter2-S3CRET"},
		{"Authorization: Bearer sup3rsecretvalue", "sup3rsecretvalue"},
		{"authorization=Basic dXNlcjpwYXNzd29yZA==", "dXNlcjpwYXNzd29yZA"},
		{"Cookie: sid=cookieValue123456; other=1", "cookieValue123456"},
		{"Set-Cookie: sid=cookieValue123456; HttpOnly", "cookieValue123456"},
		{"got bearer sup3rsecretvalue ok", "sup3rsecretvalue"},
		{"jwt " + secretCorpus[5] + " end", "sig_nature-xyz"},
		{"url https://bob:pa55w0rd!!@host.example/x", "pa55w0rd!!"},
		{"key AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE"},
		{"tok ghp_abcdefghijklmnopqrstuvwxyz0123456789", "ghp_abcdef"},
		{"slack xoxb-1234567890-abcdefghij", "xoxb-1234567890"},
		{"api_key: tok_live_abcdef0123456789", "tok_live_abcdef0123456789"},
		{"x-api-key: sup3rsecretvalue", "sup3rsecretvalue"},
		{"before\n" + pemKey + "\nafter", "FAKEKEYMATERIAL"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA truncated no end", "b3BlbnNzaC1rZXktdjEAAAAA"},
		{"-----BEGIN RSA PRIVATE KEY-----\\nMIIEFAKEFAKEFAKE\\n-----END RSA PRIVATE KEY-----", "MIIEFAKEFAKEFAKE"},
		{"-----BEGIN ENCRYPTED PRIVATE KEY-----\nQUJDREVGRw==\n-----END ENCRYPTED PRIVATE KEY-----", "QUJDREVGRw"},
		{"sk-abcdefghijklmnopqrstuvwxyz123456", "abcdefghijklmnopqrstuvwxyz"},
		{`client_secret='sup3rsecretvalue'`, "sup3rsecretvalue"},
	}
	for _, c := range cases {
		out := RedactString(c.in)
		if strings.Contains(out, c.secret) {
			t.Errorf("%q -> %q still contains %q", c.in, out, c.secret)
		}
		if RedactString(out) != out {
			t.Errorf("not idempotent: %q -> %q -> %q", c.in, out, RedactString(out))
		}
	}
	if got := RedactString("plain text about a password policy"); got != "plain text about a password policy" {
		t.Errorf("benign text altered: %q", got)
	}
	if got := RedactString("uploaded to sftp://alice@host/dir"); !strings.Contains(got, "alice@host") {
		t.Errorf("user-only URL altered: %q", got)
	}
	// non-secret text keeps the surrounding context
	if got := RedactString("login failed password=hunter2 for bob"); !strings.Contains(got, "for bob") {
		t.Errorf("context lost: %q", got)
	}
}

func TestRedactEmbeddedInKeysAndArrays(t *testing.T) {
	in := map[string]any{
		"password=hunter2-S3CRET": "v",
		"list":                    []any{"token=sup3rsecretvalue", map[string]any{"note": "Bearer sup3rsecretvalue"}},
		"pem":                     pemKey,
	}
	out, _ := RedactMap(in)
	b, _ := json.Marshal(out)
	for _, s := range []string{"hunter2", "sup3rsecretvalue", "FAKEKEYMATERIAL"} {
		if strings.Contains(string(b), s) {
			t.Errorf("%s survived: %s", s, b)
		}
	}
}

func TestRedactDeepNestingBounded(t *testing.T) {
	var v any = map[string]any{"password": "hunter2-S3CRET"}
	for i := 0; i < 500; i++ {
		v = map[string]any{"k": v}
	}
	out, err := RedactValue(v)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "hunter2") {
		t.Fatal("secret survived deep nesting")
	}
}

func TestRedactNilAndUnserialisable(t *testing.T) {
	if m, err := RedactMap(nil); m != nil || err != nil {
		t.Fatal("nil must stay nil")
	}
	if _, err := RedactMap(map[string]any{"c": make(chan int)}); err == nil {
		t.Fatal("unserialisable accepted")
	}
}

func FuzzRedact(f *testing.F) {
	for _, s := range []string{`{"password":"x"}`, `{"a":["token=abc"]}`, `{"n":{"api_key":1}}`, `{"k":"Bearer abcdefgh"}`, `[]`, `{"s":"-----BEGIN PRIVATE KEY-----\nAAA"}`} {
		f.Add([]byte(s), "hunter2-S3CRET")
	}
	f.Fuzz(func(t *testing.T, raw []byte, secret string) {
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return
		}
		out, err := RedactMap(m)
		if err != nil {
			return
		}
		again, err := RedactMap(out)
		if err != nil || !reflect.DeepEqual(out, again) {
			t.Fatalf("not idempotent:\n%v\n%v", out, again)
		}
		// Plant a distinctive secret under deny-listed keys and inside patterns; it must never survive.
		if len(secret) < 6 || strings.ContainsAny(secret, "\"\\") {
			return
		}
		plant := func(s string) map[string]any {
			return map[string]any{
				"password": s, "x": map[string]any{"api_key": s, "list": []any{map[string]any{"token": s}}},
				"free": "password=" + s, "auth": "Authorization: Bearer " + s,
			}
		}
		base, _ := RedactMap(plant("zzzzzzzz"))
		if bb, _ := json.Marshal(base); strings.Contains(string(bb), secret) {
			return // secret is a substring of the redaction skeleton itself
		}
		planted := plant(secret)
		for k, v := range m {
			planted["fz_"+k] = v
		}
		res, err := RedactMap(planted)
		if err != nil {
			return
		}
		b, _ := json.Marshal(res)
		// the secret may legitimately appear if the fuzzer's own benign input contains it; only check the planted spots
		for _, got := range []any{res["password"], res["x"], res["free"], res["auth"]} {
			gb, _ := json.Marshal(got)
			if strings.Contains(string(gb), secret) && !containsWhitespaceOrSep(secret) {
				t.Fatalf("secret %q survived in %s (full %s)", secret, gb, b)
			}
		}
	})
}

// secrets with whitespace/separators are only redacted up to the first separator
// when planted in free text (documented limitation of RedactString).
func containsWhitespaceOrSep(s string) bool { return strings.ContainsAny(s, " \t\r\n,;&'") }
