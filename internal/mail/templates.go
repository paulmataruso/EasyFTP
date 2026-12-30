// SPDX-License-Identifier: AGPL-3.0-only

package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	ttemplate "text/template"

	"github.com/jackc/pgx/v5"

	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Template names.
const (
	TplInvitationStaff    = "invitation_staff"
	TplInvitationClient   = "invitation_client"
	TplPasswordReset      = "password_reset"
	TplPasswordChanged    = "password_changed"
	TplNewIPLogin         = "new_ip_login"
	TplAccountSuspended   = "account_suspended"
	TplShareLinkCreated   = "share_link_created"
	TplShareDownloaded    = "share_downloaded"
	TplShareEmailOTP      = "share_email_otp"
	TplUploadRequestRecvd = "upload_request_received"
	TplAuditMismatch      = "audit_mismatch"
	TplKillSwitch         = "kill_switch_activated"
	TplTest               = "test"
	TplSignatureRequest   = "signature_request"
	TplSignatureSigned    = "signature_signed"
	TplSignatureDeclined  = "signature_declined"
	// The two below carry secrets (the key in the link, the code). Send them with
	// Mailer.SendNow only: the outbox would store them.
	TplEncryptedShare     = "encrypted_share"
	TplEncryptedShareCode = "encrypted_share_code"
)

// Branding is the published branding applied to every message.
type Branding struct {
	CompanyName string
	LogoURL     string // absolute URL, empty for none
	Color       string // #RRGGBB
	Tagline     string
	SupportLine string // "Questions: help@example.com, +1 555 0100"
	Footer      string
	BaseURL     string // public URL, no trailing slash
}

const defaultColor = "#1f4e79"

var colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// LoadBranding reads the published branding_state; without one, plain "EasyFTP" defaults apply.
func LoadBranding(ctx context.Context, db sqlc.DBTX, baseURL string) (Branding, error) {
	b := Branding{CompanyName: "EasyFTP", Color: defaultColor, BaseURL: strings.TrimRight(baseURL, "/")}
	row, err := sqlc.New(db).GetBrandingState(ctx, "published")
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return b, nil
		}
		return b, err
	}
	b.CompanyName = row.CompanyName
	b.Color = row.BrandColor
	b.Tagline = row.Tagline.String
	b.Footer = row.EmailFooter.String
	if row.LogoAssetID.Valid {
		b.LogoURL = b.BaseURL + "/api/v1/branding/assets/logo?variant=h64"
	}
	var parts []string
	if row.SupportEmail.Valid && row.SupportEmail.String != "" {
		parts = append(parts, row.SupportEmail.String)
	}
	if row.SupportPhone.Valid && row.SupportPhone.String != "" {
		parts = append(parts, row.SupportPhone.String)
	}
	if len(parts) > 0 {
		b.SupportLine = "Questions? Contact " + strings.Join(parts, " or ") + "."
	}
	return b, nil
}

// spec describes one message: every line is a text/template over the payload (keys "company", "base"
// and "support" are added). Lines are rendered to plain strings first, so the HTML layout escapes them
// once and the text part shows them verbatim.
type spec struct {
	subject string
	lines   []string
	action  string // button label ("" for none)
	url     string // text/template yielding the button URL
	note    string // small print under the button
}

var specs = map[string]spec{
	TplInvitationStaff: {
		subject: "You are invited to {{.company}}",
		lines: []string{"Hello {{.name}},", "{{.inviter}} has invited you to join {{.company}} as a staff member.",
			"Use the link below to choose a password. It expires {{.expires}}."},
		action: "Accept invitation", url: "{{.base}}/invite/{{q .token}}",
		note: "If you did not expect this invitation, ignore this email.",
	},
	TplInvitationClient: {
		subject: "You are invited to {{.company}}",
		lines: []string{"Hello {{.name}},", "{{.inviter}} has invited you to the {{.company}} file portal for {{.client}}.",
			"Use the link below to choose a password. It expires {{.expires}}."},
		action: "Accept invitation", url: "{{.base}}/invite/{{q .token}}",
		note: "If you did not expect this invitation, ignore this email.",
	},
	TplPasswordReset: {
		subject: "Reset your {{.company}} password",
		lines: []string{"Hello {{.name}},", "We received a request to reset your password.",
			"Use the link below to choose a new one. It expires {{.expires}} and works once."},
		action: "Reset password", url: "{{.base}}/reset/{{q .token}}",
		note: "If you did not ask for this, ignore this email; your password stays the same.",
	},
	TplPasswordChanged: {
		subject: "Your {{.company}} password was changed",
		lines: []string{"Hello {{.name}},", "Your password was changed on {{.when}}.",
			"If this was not you, contact your administrator now."},
	},
	TplNewIPLogin: {
		subject: "New sign-in to {{.company}} from {{.ip}}",
		lines: []string{"Hello {{.name}},", "Your account was signed in to on {{.when}} from an address we have not seen before.",
			"Address: {{.ip}}", "Browser: {{.user_agent}}", "If this was not you, change your password and contact your administrator."},
	},
	TplAccountSuspended: {
		subject: "Your {{.company}} account is suspended",
		lines: []string{"Hello {{.name}},", "Your account was suspended on {{.when}}. You cannot sign in or transfer files until it is restored.",
			"Contact your administrator to ask why."},
	},
	TplShareLinkCreated: {
		subject: "{{.sender}} shared \"{{.label}}\" with you",
		lines: []string{"{{.sender}} shared \"{{.label}}\" with you through {{.company}}.",
			"The link expires {{.expires}}."},
		action: "Open shared files", url: "{{.base}}/s/{{q .token}}",
		note: "Anyone with this link can use it until it expires. Do not forward it.",
	},
	TplShareDownloaded: {
		subject: "\"{{.label}}\" was downloaded",
		lines:   []string{"Your share link \"{{.label}}\" was used to download {{.file}} on {{.when}}.", "Downloader address: {{.ip}}"},
		action:  "View share", url: "{{.base}}/shares",
	},
	TplShareEmailOTP: {
		subject: "Your {{.company}} verification code",
		lines:   []string{"Your code to open \"{{.label}}\" is:", "{{.code}}", "It expires in {{.minutes}} minutes. Do not share it."},
		note:    "If you did not request this code, ignore this email.",
	},
	TplUploadRequestRecvd: {
		subject: "Files received on \"{{.label}}\"",
		lines: []string{"{{.count}} file(s) arrived through your upload request \"{{.label}}\" on {{.when}}.",
			"Latest file: {{.file}}", "Sender address: {{.ip}}"},
		action: "View files", url: "{{.base}}/shares",
	},
	TplAuditMismatch: {
		subject: "Audit log integrity check failed",
		lines: []string{"The audit log integrity check found a mismatch on {{.when}}.", "Detail: {{.detail}}",
			"Investigate immediately. The audit log may have been altered."},
		action: "Open audit log", url: "{{.base}}/admin/audit",
	},
	TplKillSwitch: {
		subject: "Kill switch activated",
		lines: []string{"The kill switch was activated on {{.when}}.", "Reason: {{.reason}}", "Activated by: {{.actor}}",
			"File access is restricted until the kill switch is released."},
		action: "Open settings", url: "{{.base}}/admin/audit",
	},
	TplSignatureRequest: {
		subject: "{{.sender}} asks you to sign \"{{.document}}\"",
		lines: []string{"{{.sender}} has asked you to sign \"{{.document}}\" through {{.company}}.",
			"{{if .message}}Message: {{.message}}{{end}}", "The link expires {{.expires}} and can be used to sign once."},
		action: "Review and sign", url: "{{.base}}/sign/{{q .token}}",
		note: "This link is personal. Do not forward it. If you did not expect this request, ignore this email.",
	},
	TplSignatureSigned: {
		subject: "\"{{.document}}\" was signed",
		lines: []string{"{{.signer}} ({{.email}}) signed \"{{.document}}\" on {{.when}}.",
			"The signed copy is saved beside the original as \"{{.file}}\".", "Signer address: {{.ip}}"},
		action: "Open files", url: "{{.base}}/p/{{q .project}}/files",
	},
	TplSignatureDeclined: {
		subject: "\"{{.document}}\" was not signed",
		lines: []string{"{{.email}} declined to sign \"{{.document}}\" on {{.when}}.",
			"{{if .reason}}Reason given: {{.reason}}{{end}}"},
		action: "Open files", url: "{{.base}}/p/{{q .project}}/files",
	},
	TplEncryptedShare: {
		subject: "{{.sender}} sent you an encrypted file",
		lines: []string{"{{.sender}} has sent you an encrypted file through {{.company}}.",
			"{{if .message}}Message: {{.message}}{{end}}",
			"To open it you need a one-time code, which {{.sender}} gives you separately. The link expires {{.expires}}."},
		action: "Open encrypted file", url: "{{.link}}",
		note: "This link holds the key to the file. Do not forward it. If you did not expect it, ignore this email.",
	},
	TplEncryptedShareCode: {
		subject: "Your code for the file from {{.sender}}",
		lines: []string{"The one-time code for the encrypted file {{.sender}} sent you is:", "{{.code}}",
			"Enter it on the page opened by the link in the other email. It stops working {{.expires}}."},
		note: "Do not share this code. If you did not expect it, ignore this email.",
	},
	TplTest: {
		subject: "{{.company}} test email",
		lines:   []string{"This is a test message from {{.company}}.", "Email delivery is working."},
	},
}

// Known reports whether name is a defined template.
func Known(name string) bool { _, ok := specs[name]; return ok }

// Names lists the template names.
func Names() []string {
	out := make([]string, 0, len(specs))
	out = append(out, TplInvitationStaff, TplInvitationClient, TplPasswordReset, TplPasswordChanged, TplNewIPLogin,
		TplAccountSuspended, TplShareLinkCreated, TplShareDownloaded, TplShareEmailOTP, TplUploadRequestRecvd,
		TplAuditMismatch, TplKillSwitch, TplTest,
		TplSignatureRequest, TplSignatureSigned, TplSignatureDeclined,
		TplEncryptedShare, TplEncryptedShareCode)
	return out
}

var funcs = ttemplate.FuncMap{"q": url.PathEscape}

// Rendered is a finished message body.
type Rendered struct{ Subject, Text, HTML string }

type view struct {
	Brand  Branding
	Title  string
	Color  string
	Lines  []string
	Code   bool // the second line is a code, shown large
	Action string
	URL    string
	Note   string
}

var layout = template.Must(template.New("layout").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Title}}</title></head>
<body style="margin:0;padding:0;background:#f4f5f7;font-family:Arial,Helvetica,sans-serif;color:#1c2026;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#f4f5f7;"><tr><td align="center" style="padding:24px 12px;">
<table role="presentation" width="560" cellpadding="0" cellspacing="0" style="max-width:560px;width:100%;background:#ffffff;border-top:4px solid {{.Color}};">
<tr><td style="padding:24px 28px 8px 28px;">{{if .Brand.LogoURL}}<img src="{{.Brand.LogoURL}}" alt="{{.Brand.CompanyName}}" height="32" style="display:block;border:0;height:32px;">{{else}}<span style="font-size:18px;font-weight:bold;color:{{.Color}};">{{.Brand.CompanyName}}</span>{{end}}</td></tr>
<tr><td style="padding:8px 28px 24px 28px;font-size:15px;line-height:1.5;">
{{range $i, $l := .Lines}}<p style="margin:0 0 14px 0;{{if and $.Code (eq $i 1)}}font-size:26px;letter-spacing:4px;font-weight:bold;font-family:Consolas,monospace;{{end}}">{{$l}}</p>
{{end}}{{if .Action}}<p style="margin:20px 0;"><a href="{{.URL}}" style="display:inline-block;background:{{.Color}};color:#ffffff;text-decoration:none;padding:10px 20px;border-radius:4px;">{{.Action}}</a></p>
<p style="margin:0 0 14px 0;font-size:13px;color:#5a6270;">If the button does not work, copy this address into your browser: {{.URL}}</p>{{end}}
{{if .Note}}<p style="margin:0 0 14px 0;font-size:13px;color:#5a6270;">{{.Note}}</p>{{end}}</td></tr>
<tr><td style="padding:16px 28px;border-top:1px solid #e3e6ea;font-size:12px;color:#5a6270;line-height:1.5;">
{{if .Brand.Tagline}}{{.Brand.Tagline}}<br>{{end}}{{if .Brand.SupportLine}}{{.Brand.SupportLine}}<br>{{end}}{{if .Brand.Footer}}{{.Brand.Footer}}{{end}}</td></tr>
</table></td></tr></table></body></html>
`))

func execText(name, src string, data map[string]any) (string, error) {
	t, err := ttemplate.New(name).Funcs(funcs).Option("missingkey=error").Parse(src)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// Render builds subject, text and HTML for a template. All payload values are escaped in HTML;
// values with line breaks are flattened in the subject.
func Render(name string, b Branding, payload map[string]any) (Rendered, error) {
	sp, ok := specs[name]
	if !ok {
		return Rendered{}, fmt.Errorf("unknown email template %q", name)
	}
	data := map[string]any{}
	for k, v := range payload {
		data[k] = v
	}
	data["company"], data["base"], data["support"] = b.CompanyName, b.BaseURL, b.SupportLine
	v := view{Brand: b, Color: b.Color, Action: sp.action, Code: name == TplShareEmailOTP || name == TplEncryptedShareCode}
	if !colorRe.MatchString(v.Color) {
		v.Color = defaultColor
	}
	subj, err := execText(name+".subject", sp.subject, data)
	if err != nil {
		return Rendered{}, err
	}
	v.Title = oneLine(subj)
	for i, l := range sp.lines {
		s, err := execText(fmt.Sprintf("%s.%d", name, i), l, data)
		if err != nil {
			return Rendered{}, err
		}
		if s != "" { // optional lines render empty
			v.Lines = append(v.Lines, s)
		}
	}
	if sp.url != "" {
		if v.URL, err = execText(name+".url", sp.url, data); err != nil {
			return Rendered{}, err
		}
	}
	v.Note = sp.note
	var h bytes.Buffer
	if err := layout.Execute(&h, v); err != nil {
		return Rendered{}, err
	}
	var t strings.Builder
	t.WriteString(b.CompanyName + "\n\n")
	for _, l := range v.Lines {
		t.WriteString(l + "\n\n")
	}
	if v.Action != "" {
		t.WriteString(v.Action + ": " + v.URL + "\n\n")
	}
	if v.Note != "" {
		t.WriteString(v.Note + "\n\n")
	}
	t.WriteString("--\n")
	for _, s := range []string{b.Tagline, b.SupportLine, b.Footer} {
		if s != "" {
			t.WriteString(s + "\n")
		}
	}
	return Rendered{Subject: v.Title, Text: t.String(), HTML: h.String()}, nil
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
