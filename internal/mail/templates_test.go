// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

var brand = Branding{CompanyName: "Acme Files", LogoURL: "https://files.example.test/api/v1/branding/assets/logo?variant=h64",
	Color: "#0a7c5a", Tagline: "Secure file exchange", SupportLine: "Questions? Contact help@acme.test.",
	Footer: "Acme Ltd, 1 Main Street", BaseURL: "https://files.example.test"}

var samples = map[string]map[string]any{
	TplInvitationStaff:    {"name": "Sam", "inviter": "Pat Admin", "client": "", "token": "tok/123", "expires": "on 2026-12-20 10:00 UTC"},
	TplInvitationClient:   {"name": "Casey", "inviter": "Pat Admin", "client": "Globex", "token": "tok123", "expires": "on 2026-12-20 10:00 UTC"},
	TplPasswordReset:      {"name": "Sam", "token": "rst456", "expires": "on 2026-12-07 11:00 UTC"},
	TplPasswordChanged:    {"name": "Sam", "when": "2026-12-06 09:30 UTC", "ip": "203.0.113.9"},
	TplNewIPLogin:         {"name": "Sam", "ip": "203.0.113.9", "user_agent": "Firefox 140", "when": "2026-12-06 09:30 UTC"},
	TplAccountSuspended:   {"name": "Sam", "when": "2026-12-06 09:30 UTC"},
	TplShareLinkCreated:   {"sender": "Pat Admin", "label": "Q4 report", "token": "shr789", "expires": "on 2026-12-31 00:00 UTC"},
	TplShareDownloaded:    {"label": "Q4 report", "file": "report.pdf", "ip": "198.51.100.4", "when": "2026-12-06 09:30 UTC"},
	TplShareEmailOTP:      {"label": "Q4 report", "code": "482913", "minutes": 10},
	TplUploadRequestRecvd: {"label": "Contracts", "file": "signed.pdf", "count": 2, "ip": "198.51.100.4", "when": "2026-12-06 09:30 UTC"},
	TplAuditMismatch:      {"detail": "chain break at sequence 1204", "when": "2026-12-06 09:30 UTC"},
	TplKillSwitch:         {"reason": "suspected credential theft", "actor": "Pat Admin", "when": "2026-12-06 09:30 UTC"},
	TplTest:               {},
	TplEncryptedShare:     {"sender": "Pat Admin", "message": "Call me for the code.", "link": "https://files.example.test/enc/x#k=abc", "expires": "on 2026-12-31 00:00 UTC"},
	TplEncryptedShareCode: {"sender": "Pat Admin", "code": "ABCD-EFGH", "expires": "on 2026-12-31 00:00 UTC"},
	TplSignatureRequest:   {"sender": "Pat Admin", "document": "Contract.pdf", "message": "Please sign by Friday.", "token": "sig321", "expires": "on 2026-12-31 00:00 UTC"},
	TplSignatureSigned:    {"signer": "Jane Signer", "email": "jane@example.test", "document": "Contract.pdf", "file": "Contract (signed).pdf", "ip": "198.51.100.4", "when": "2026-12-06 09:30 UTC", "project": "p1"},
	TplSignatureDeclined:  {"email": "jane@example.test", "document": "Contract.pdf", "reason": "", "when": "2026-12-06 09:30 UTC", "project": "p1"},
}

func TestEverySpecHasASample(t *testing.T) {
	for _, n := range Names() {
		if _, ok := samples[n]; !ok {
			t.Errorf("no sample for template %s", n)
		}
	}
	if len(Names()) != len(specs) {
		t.Errorf("Names() out of step with specs")
	}
}

func TestRenderGolden(t *testing.T) {
	for _, n := range Names() {
		out, err := Render(n, brand, samples[n])
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if strings.Contains(out.Text+out.HTML+out.Subject, "!") {
			// the copy rule: no exclamation marks (the doctype is the only legitimate one)
			if strings.Contains(out.Text+out.Subject, "!") || strings.Contains(strings.Replace(out.HTML, "<!DOCTYPE", "", 1), "!") {
				t.Errorf("%s contains an exclamation mark", n)
			}
		}
		got := "Subject: " + out.Subject + "\n\n" + out.Text + "\n=====HTML=====\n" + out.HTML
		path := filepath.Join("testdata", n+".golden")
		if *update {
			_ = os.MkdirAll("testdata", 0o755)
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (run go test -update)", n, err)
		}
		if string(want) != got {
			t.Errorf("%s differs from golden file %s (run go test -update to accept)", n, path)
		}
	}
}

func TestRenderEscapesUserData(t *testing.T) {
	xss := `<script>alert(1)</script>"><img src=x onerror=alert(2)>`
	b := brand
	b.CompanyName, b.Tagline, b.Footer, b.SupportLine = xss, xss, xss, xss
	b.Color = `red;} body{display:none`
	data := map[string]any{"name": xss, "inviter": xss, "client": xss, "token": `a"b<c>/?x=1&y=2`, "expires": xss}
	for _, tpl := range []string{TplInvitationClient, TplPasswordReset} {
		out, err := Render(tpl, b, data)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"<script>", "<img src=x", "<img src=\"x"} {
			if strings.Contains(out.HTML, bad) {
				t.Errorf("%s: unescaped %q in HTML", tpl, bad)
			}
		}
		if !strings.Contains(out.HTML, "&lt;script&gt;") {
			t.Errorf("%s: payload not shown escaped", tpl)
		}
		if strings.Contains(out.HTML, "display:none") || !strings.Contains(out.HTML, defaultColor) {
			t.Errorf("%s: invalid brand colour not replaced", tpl)
		}
		if strings.Contains(out.Subject, "\n") {
			t.Errorf("subject has a line break")
		}
	}
	out, _ := Render(TplPasswordReset, b, data)
	if !strings.Contains(out.Text, "/reset/a%22b%3Cc%3E%2F%3Fx=1&y=2") {
		t.Errorf("token not path-escaped in link: %s", out.Text)
	}
}

func TestRenderMissingKeyIsError(t *testing.T) {
	if _, err := Render(TplPasswordReset, brand, map[string]any{"name": "x"}); err == nil {
		t.Fatal("expected error for missing token")
	}
	if _, err := Render("nope", brand, nil); err == nil {
		t.Fatal("expected error for unknown template")
	}
}
