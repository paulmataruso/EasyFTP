// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import "strings"

// problemMessages is the single code -> plain-language reason table. It fills
// Problem.detail when a handler did not set one, so every client that shows
// detail ?? title has something meaningful to say.
var problemMessages = map[string]string{
	"code_taken":                 "That client code is already used by another client.",
	"email_taken":                "That email address is already used by another account.",
	"username_taken":             "That username is already taken.",
	"grant_exists":               "This client already has access to this project.",
	"rule_exists":                "That rule already exists.",
	"name_conflict":              "That name is already in use here. Choose a different name.",
	"role_in_use":                "This role is still assigned to people, so it cannot be deleted.",
	"role_built_in":              "Built-in roles cannot be changed or deleted.",
	"master_protected":           "The client master account cannot be changed or removed this way.",
	"admin_protected":            "The main administrator account cannot be changed or removed.",
	"admin_exists":               "An administrator account already exists.",
	"user_not_deletable":         "This account cannot be deleted. Deactivate it instead.",
	"client_not_deletable":       "This client cannot be deleted because it still has history. Archive it instead.",
	"client_archived":            "This client is archived. Restore it first.",
	"invalid_state":              "That isn't possible in the current state.",
	"password_reset_unavailable": "A password reset can't be sent for this account. It must be active and have an email address.",
	"invitation_not_pending":     "This invitation has already been used or cancelled.",
	"target_not_eligible":        "That person can't be chosen for this.",
	"would_lock_out_caller":      "That change would lock you out. Add your own address first or turn it off.",
	"master_exists":              "This client already has a master account.",
	"already_master":             "That person is already the client master.",
	"pin_limit":                  "You can pin up to 8 projects. Unpin one first.",
	"scan_hold":                  "This file is being held until its virus scan completes.",
	"scan_pending":               "This file is still being scanned. Try again in a moment.",
	"project_not_deleted":        "This project hasn't been deleted.",
	"restore_parent_missing":     "The original folder no longer exists, so this can't be restored there.",
	"parent_not_folder":          "The destination is not a folder.",
	"invalid_move":               "A folder can't be moved into itself.",
	"symlink_refused":            "Links are not allowed.",
	"version_conflict":           "This was changed by someone else. Reload and try again.",
	"version_current":            "That is already the current version.",
	"not_retryable":              "This can't be retried.",
	"verification_running":       "A verification is already running.",
	"upload_interrupted":         "The upload was interrupted. Please start it again.",
	"quota_exceeded":             "This project has run out of storage quota.",
	"insufficient_storage":       "The server is out of storage space.",
	"file_too_large":             "That file is larger than the allowed size.",
	"too_many_items":             "Too many items were selected.",
	"preview_unsupported":        "A preview isn't available for this kind of file.",
	"cad_preview_not_ready":      "The drawing preview isn't ready yet.",
	"office_unsupported":         "This kind of file can't be opened in the editor.",
	"pdf_required":               "Only PDF files can be sent for signing.",
	"pdf_unsupported":            "This PDF can't be read, so it can't be signed.",
	"pdf_too_large":              "PDFs over 40 MB can't be sent for signing.",
	"encrypted_share_limit":      "You have too many encrypted files waiting. Revoke some first.",
	"encrypted_share_closed":     "This encrypted send is already revoked or expired.",
	"encryption_busy":            "The server is encrypting other files. Try again shortly.",
	"enc_wrong_code":             "That code is not correct.",
	"enc_locked":                 "Too many wrong codes. Wait a while and try again.",
	"enc_expired":                "This link has expired.",
	"enc_revoked":                "The sender revoked this link.",
	"enc_used_up":                "This file has been opened the maximum number of times.",
	"enc_unavailable":            "This file is no longer available. Contact the sender.",
	"signature_limit":            "You have too many signature requests waiting. Cancel some first.",
	"signature_closed":           "This signature request is already closed.",
	"signature_busy":             "This document is being signed right now. Wait a moment and reload.",
	"signing_busy":               "The server is busy processing documents. Try again in a moment.",
	"signing_not_allowed":        "PDF signing is not allowed by your organization's sharing policy.",
	"signature_expired":          "This signing link has expired.",
	"signature_signed":           "This document has already been signed.",
	"signature_canceled":         "The sender canceled this signature request.",
	"signature_declined":         "This signature request was declined.",
	"signature_unavailable":      "This document is no longer available for signing. Contact the sender.",
	"convert_unsupported":        "This file can't be converted to that format.",
	"conversion_queue_full":      "You have too many conversions waiting. Try again when some have finished.",
	"exceeds_ceiling":            "That is more access than the client is allowed to have.",
	"audit_unhealthy":            "Changes are paused because the audit log is unavailable.",
	"audit_unavailable":          "Changes are paused because the audit log is unavailable.",
	"service_unavailable":        "The service is busy. Please try again.",
	"reauth_required":            "Please confirm your password to continue.",
	"payload_too_large":          "That request is too large.",
	"unsupported_media_type":     "That kind of content isn't supported.",
	"invalid_credentials":        "The username or password is incorrect.",
	"password_change_required":   "You must change your password before continuing.",
	"unauthenticated":            "Please sign in to continue.",
	"sharing_disabled":           "Sharing is turned off.",
	"email_not_configured":       "Email isn't set up, so nothing can be sent.",
	"share_revoked":              "This link is no longer active.",
	"ip_not_allowed":             "The administration area is not available from your current network address.",
	"internal_error":             "Something went wrong on our side. Please try again.",
	"not_found":                  "That item doesn't exist or you don't have access to it.",
}

// problemDetail picks the reason for a problem that has none: the field
// messages of a validation problem, else the code table.
func problemDetail(p *ProblemError) string {
	if len(p.Errors) > 0 {
		var msgs []string
		seen := map[string]bool{}
		for _, fe := range p.Errors {
			m := ""
			if fe.Message != nil {
				m = strings.TrimSpace(*fe.Message)
			}
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			msgs = append(msgs, strings.TrimRight(m, "."))
			if len(msgs) == 3 {
				break
			}
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, ". ") + "."
		}
		if p.Code == "validation_failed" {
			return "Some of the information entered isn't valid. Check the highlighted fields."
		}
	}
	return problemMessages[p.Code]
}
