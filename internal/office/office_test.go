// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

var secret = []byte("test-secret-test-secret-test-secret-123")

func TestJWTRoundTrip(t *testing.T) {
	now := time.Now()
	tok, err := SignJWT(secret, map[string]any{"a": "b"}, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	body, err := VerifyJWT(secret, tok, now)
	if err != nil || !strings.Contains(string(body), `"a":"b"`) {
		t.Fatalf("verify: %s %v", body, err)
	}
	parts := strings.Split(tok, ".")
	bad := map[string]string{
		"other key": tok,
		"expired":   tok,
		"tampered":  parts[0] + "." + b64.EncodeToString([]byte(`{"a":"c"}`)) + "." + parts[2],
		"alg none":  b64.EncodeToString([]byte(`{"alg":"none"}`)) + "." + parts[1] + ".",
		"garbage":   "x",
		"empty":     "",
	}
	for name, v := range bad {
		key, at := secret, now
		if name == "other key" {
			key = []byte("another")
		}
		if name == "expired" {
			at = now.Add(time.Hour)
		}
		if _, err := VerifyJWT(key, v, at); !errors.Is(err, ErrToken) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestParseCallback(t *testing.T) {
	now := time.Now()
	payload := map[string]any{"key": "k1", "status": 2, "url": "http://h/onlyoffice/cache/f", "users": []string{"u"}}
	signed, _ := SignJWT(secret, map[string]any{"payload": payload}, now, time.Minute)
	// The unsigned body claims something else: only the signed content counts.
	cb, err := ParseCallback(secret, "Bearer "+signed, []byte(`{"key":"forged","status":4}`), now)
	if err != nil || cb.Key != "k1" || cb.Status != 2 || cb.URL == "" || len(cb.Users) != 1 {
		t.Fatalf("header token: %+v %v", cb, err)
	}
	inBody, _ := SignJWT(secret, payload, now, time.Minute)
	body, _ := json.Marshal(map[string]any{"key": "forged", "token": inBody})
	if cb, err = ParseCallback(secret, "", body, now); err != nil || cb.Key != "k1" {
		t.Fatalf("body token: %+v %v", cb, err)
	}
	for name, c := range map[string][2]string{
		"unsigned":   {"", `{"key":"k1","status":2}`},
		"bad header": {"Bearer " + signed + "x", `{}`},
		"no payload": {"Bearer " + inBody, `{}`},
	} {
		if _, err := ParseCallback(secret, c[0], []byte(c[1]), now); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestVerifyDownload(t *testing.T) {
	now := time.Now()
	const link = "http://app:8080/api/v1/office/content/abc.def"
	sign := func(u string) string {
		h, _ := SignJWT(secret, map[string]any{"payload": map[string]any{"url": u}}, now, time.Minute)
		return "Bearer " + h
	}
	if err := VerifyDownload(secret, sign(link), link, now); err != nil {
		t.Fatal(err)
	}
	for name, signed := range map[string]string{
		"another link":   "http://app:8080/api/v1/office/content/other.token",
		"only a suffix":  "http://app:8080/elsewhere/abc.def",
		"longer path":    "http://app:8080/x/api/v1/office/content/abc.def",
		"query trickery": "http://app:8080/x?y=/api/v1/office/content/abc.def",
	} {
		if VerifyDownload(secret, sign(signed), link, now) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if VerifyDownload(secret, "", link, now) == nil {
		t.Error("an unsigned download was accepted")
	}
}

func TestJWTRequiresExpiry(t *testing.T) {
	s := jwtHeader + "." + b64.EncodeToString([]byte(`{"a":"b"}`))
	if _, err := VerifyJWT(secret, s+"."+b64.EncodeToString(mac(secret, s)), time.Now()); !errors.Is(err, ErrToken) {
		t.Errorf("token without exp: %v", err)
	}
}

func TestRewriteURL(t *testing.T) {
	const base = "http://documentserver"
	for in, want := range map[string]string{
		"http://172.16.0.45/onlyoffice/cache/files/a.docx?md5=1&e=2": "http://documentserver/cache/files/a.docx?md5=1&e=2",
		"https://files.example.com:8443/onlyoffice/cache/x":          "http://documentserver/cache/x",
		"http://documentserver/cache/files/out.pdf":                  "http://documentserver/cache/files/out.pdf",
		"http://evil.example/cache/x":                                "",
		"http://evil.example/a/onlyoffice/x":                         "",
		"http://documentserver.evil.example/x":                       "",
		"file:///etc/passwd":                                         "",
		"":                                                           "",
	} {
		got, err := RewriteURL(in, base)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
}

func TestLinksAndKeys(t *testing.T) {
	now := time.Now()
	tok := SignLink(secret, Link{Kind: LinkContent, NodeID: "n", VersionNo: 3}, now, time.Minute)
	l, err := VerifyLink(secret, tok, LinkContent, now)
	if err != nil || l.NodeID != "n" || l.VersionNo != 3 || l.Nonce == "" {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := VerifyLink(secret, tok, LinkCallback, now); err == nil {
		t.Error("kind not checked")
	}
	if _, err := VerifyLink(secret, tok, LinkContent, now.Add(time.Hour)); err == nil {
		t.Error("expiry not checked")
	}
	if _, err := VerifyLink([]byte("other"), tok, LinkContent, now); err == nil {
		t.Error("signature not checked")
	}
	k := DocKey("n", 1, []byte{1}, "s")
	if len(k) > 128 || k != DocKey("n", 1, []byte{1}, "s") {
		t.Fatal("key must be stable and short")
	}
	for _, other := range []string{DocKey("m", 1, []byte{1}, "s"), DocKey("n", 2, []byte{1}, "s"), DocKey("n", 1, []byte{2}, "s"), DocKey("n", 1, []byte{1}, "t")} {
		if other == k {
			t.Error("key did not change")
		}
	}
}

func TestClassify(t *testing.T) {
	for name, want := range map[string]string{
		"a.DOCX": "word/true", "a.doc": "word/true", "a.txt": "word/true", "b.xlsx": "cell/true", "b.csv": "cell/true",
		"c.ppt": "slide/true", "c.odp": "slide/true", "m.docm": "word/false", "m.xlsm": "cell/false", "m.ppsx": "slide/false",
		"x.exe": "", "x.pdf": "", "noext": "", "x.png": "",
	} {
		got := ""
		if f, ok := Classify(name); ok {
			got = f.DocumentType + "/" + map[bool]string{true: "true", false: "false"}[f.Editable]
		}
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if got := Targets("a.docx"); !slices.Contains(got, "pdf") || slices.Contains(got, "docx") {
		t.Errorf("docx targets %v", got)
	}
	if got := Targets("p.JPG"); !slices.Equal(got, []string{"pdf"}) {
		t.Errorf("image targets %v", got)
	}
	if Targets("x.zip") != nil {
		t.Error("zip has no targets")
	}
	if !convertibleBack("docx", "odt") || convertibleBack("docx", "doc") || convertibleBack("xlsx", "xls") {
		t.Error("convertibleBack")
	}
}

func TestClientSignsAndPolls(t *testing.T) {
	var calls int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		claims, err := VerifyJWT(secret, bearer(r.Header.Get("Authorization")), time.Now())
		var c struct{ Payload map[string]any }
		if err != nil || json.Unmarshal(claims, &c) != nil || r.Header.Get("Accept") != "application/json" {
			t.Errorf("unsigned request %v", err)
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		if body["url"] != c.Payload["url"] {
			t.Error("signature does not cover the body")
		}
		if r.URL.Path == "/command" {
			_, _ = w.Write([]byte(`{"error":1}`))
			return
		}
		calls++
		switch {
		case body["key"] == "bad":
			_, _ = w.Write([]byte(`{"error":-3}`))
		case calls < 3:
			_, _ = w.Write([]byte(`{"endConvert":false,"percent":10}`))
		default:
			_, _ = w.Write([]byte(`{"endConvert":true,"fileUrl":"` + srv.URL + `/cache/out.pdf"}`))
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Secret: secret, Poll: time.Millisecond}
	got, err := c.Convert(context.Background(), ConvertRequest{Key: "k", URL: "http://app/x", From: "docx", To: "pdf"})
	if err != nil || got != srv.URL+"/cache/out.pdf" || calls != 3 {
		t.Fatalf("%q %v after %d", got, err, calls)
	}
	_, err = c.Convert(context.Background(), ConvertRequest{Key: "bad", From: "docx", To: "pdf"})
	var ce *ConversionError
	if !errors.As(err, &ce) || ce.Code != -3 || !ce.Permanent() {
		t.Fatalf("error code: %v", err)
	}
	if code, err := c.Command(context.Background(), "info", "k"); err != nil || code != CommandUnknownKey {
		t.Fatalf("command: %d %v", code, err)
	}
}
