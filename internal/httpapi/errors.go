// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"errors"
	"net/http"

	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authn"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/store"
)

// mapErr turns the errors a handler meets into problems. Already-formed
// *ProblemError values pass through; unknown errors are returned unchanged
// (the response hook renders them as 500 internal_error without leaking text).
//
//	auditlog.ErrUnavailable        503 audit_unavailable (fail closed)
//	authz.ErrNotFound/ErrForbidden 404 not_found
//	store.ErrNotFound              404 not_found
//	store.ErrUsernameTaken         409 username_taken   (likewise email_taken, code_taken, ...)
//	store.ErrSerialization, authn.ErrBusy   503 service_unavailable
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *ProblemError
	if errors.As(err, &pe) {
		return err
	}
	conflict := func(code string) error { return &ProblemError{Status: http.StatusConflict, Code: code} }
	switch {
	case errors.Is(err, auditlog.ErrUnavailable):
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "audit_unavailable", RetryAfterSeconds: 5}
	case errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden), errors.Is(err, store.ErrNotFound), errors.Is(err, authn.ErrNotFound):
		return errNotFound()
	case errors.Is(err, store.ErrUsernameTaken):
		return conflict("username_taken")
	case errors.Is(err, store.ErrEmailTaken):
		return conflict("email_taken")
	case errors.Is(err, store.ErrCodeTaken):
		return conflict("code_taken")
	case errors.Is(err, store.ErrGrantExists):
		return conflict("grant_exists")
	case errors.Is(err, store.ErrRoleNameTaken):
		return conflict("name_conflict")
	case errors.Is(err, store.ErrPinLimit):
		return conflict("pin_limit")
	case errors.Is(err, store.ErrSerialization), errors.Is(err, authn.ErrBusy):
		return &ProblemError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", RetryAfterSeconds: 2}
	}
	return err
}
