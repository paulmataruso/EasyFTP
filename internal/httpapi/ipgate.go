// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"net/http"
	"net/netip"
	"strings"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

// Admin-area IP allow-list. When the security setting
// admin_area_ip_allowlist_enabled is on, every /api/v1/admin/* request is
// checked against the ip_rules whose scope is web, all or admin_web:
//
//   - a matching deny rule blocks;
//   - if at least one allow rule exists, the address must match one;
//   - with no allow rules (the list is "enabled" but empty) only deny rules
//     apply, so enabling the switch on an empty list cannot lock everyone out.
//
// The same decision is simulated before a rule is added, changed or removed,
// and before the switch is turned on, and refused with 409 would_lock_out_caller
// when it would block the caller. Protocol-scope rules are enforced separately,
// in the SFTPGo auth hook.

type ipRule struct {
	prefix netip.Prefix
	allow  bool
}

func adminScope(scope string) bool { return scope == "web" || scope == "all" || scope == "admin_web" }

// adminIPAllowed applies the rules to ip. An unparsable address is refused when
// any rule exists (fail closed).
func adminIPAllowed(rules []ipRule, ip netip.Addr) bool {
	if len(rules) == 0 {
		return true
	}
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	hasAllow, matched := false, false
	for _, r := range rules {
		in := r.prefix.Contains(ip)
		switch {
		case !r.allow && in:
			return false
		case r.allow:
			hasAllow = true
			matched = matched || in
		}
	}
	return !hasAllow || matched
}

func adminRulesOf(rows []sqlc.ListIpRulesAdminRow, skip pgIDer) []ipRule {
	var out []ipRule
	for _, r := range rows {
		if !adminScope(r.Scope) || (skip != nil && skip.Equal(r.ID.Bytes)) {
			continue
		}
		out = append(out, ipRule{prefix: r.Cidr, allow: r.Action == "allow"})
	}
	return out
}

type pgIDer interface{ Equal([16]byte) bool }

type uuidBytes [16]byte

func (u uuidBytes) Equal(o [16]byte) bool { return [16]byte(u) == o }

// adminAllowlistOn reports the stored switch.
func (c *core) adminAllowlistOn(ctx context.Context) (bool, error) {
	sec := newSecurity()
	if _, err := c.loadSettingSection(ctx, "security", sec); err != nil {
		return false, err
	}
	return sec.AdminAreaIPAllowlistEnabled, nil
}

// adminIPGate blocks /api/v1/admin/* requests from addresses the admin-area
// allow-list refuses. It runs after loadSession so the denial is audited with
// whoever was signed in.
func (c *core) adminIPGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/admin/") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		on, err := c.adminAllowlistOn(ctx)
		if err != nil {
			c.logger().Error("admin ip allow-list: settings unreadable", "err", err)
			WriteProblem(w, r, &ProblemError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", RetryAfterSeconds: 5})
			return
		}
		if !on {
			next.ServeHTTP(w, r)
			return
		}
		rows, err := c.q.ListIpRulesAdmin(ctx)
		if err != nil {
			c.logger().Error("admin ip allow-list: rules unreadable", "err", err)
			WriteProblem(w, r, &ProblemError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", RetryAfterSeconds: 5})
			return
		}
		ip := clientIPFrom(ctx)
		if adminIPAllowed(adminRulesOf(rows, nil), ip) {
			next.ServeHTTP(w, r)
			return
		}
		ev := auditlog.New(ctx, "security.ip.blocked", audit.OutcomeDenied,
			auditlog.Meta("rule", "admin_area_ip_allowlist"), auditlog.Meta("detail", "admin area"), auditlog.Reason("ip_rule"))
		if err := auditlog.Standalone(ctx, c.d.DB, c.d.Audit, ev); err != nil {
			c.logger().Error("admin ip allow-list: audit write failed for a blocked request", "err", err)
		}
		WriteProblem(w, r, &ProblemError{Status: http.StatusForbidden, Code: "ip_not_allowed"})
	})
}

// wouldLockOutAdmin simulates the admin-area decision for the caller with the
// stored rules, minus skip, plus extra. Without a usable caller address it
// cannot judge and allows.
func (c *core) wouldLockOutAdmin(ctx context.Context, q *sqlc.Queries, skip pgIDer, extra *ipRule) (bool, error) {
	ip := clientIPFrom(ctx)
	if !ip.IsValid() {
		return false, nil
	}
	rows, err := q.ListIpRulesAdmin(ctx)
	if err != nil {
		return false, err
	}
	rules := adminRulesOf(rows, skip)
	if extra != nil {
		rules = append(rules, *extra)
	}
	return !adminIPAllowed(rules, ip), nil
}

func lockedOut() *ProblemError {
	return &ProblemError{Status: http.StatusConflict, Code: "would_lock_out_caller"}
}
