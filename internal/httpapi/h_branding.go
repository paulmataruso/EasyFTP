// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/paulmataruso/easyftp/internal/audit"
	"github.com/paulmataruso/easyftp/internal/auditlog"
	"github.com/paulmataruso/easyftp/internal/authz"
	"github.com/paulmataruso/easyftp/internal/branding"
	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/ids"
	"github.com/paulmataruso/easyftp/internal/store"
	"github.com/paulmataruso/easyftp/internal/store/sqlc"
)

const (
	defaultCompany = "EasyFTP"
	defaultColor   = "#2563EB"
	assetBase      = "/api/v1/branding/assets/"
	draftAssetBase = "/api/v1/admin/branding/assets/"
	immutableCache = "public, max-age=31536000, immutable"
)

// ----------------------------------------------------------------- state

func defaultBranding(state string) sqlc.AppBrandingState {
	return sqlc.AppBrandingState{State: state, CompanyName: defaultCompany, BrandColor: defaultColor}
}

// brandingState loads a state row; ok is false when it does not exist.
func brandingState(ctx context.Context, q *sqlc.Queries, state string) (sqlc.AppBrandingState, bool, error) {
	st, err := q.GetBrandingState(ctx, state)
	if errors.Is(err, store.ErrNotFound) {
		return defaultBranding(state), false, nil
	}
	return st, err == nil, err
}

type assetRef struct {
	row sqlc.AppBrandingAsset
	ok  bool
}

func (s *Server) assetOf(ctx context.Context, q *sqlc.Queries, id pgtype.UUID) (assetRef, error) {
	if !id.Valid {
		return assetRef{}, nil
	}
	a, err := q.GetBrandingAsset(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return assetRef{}, nil
	}
	return assetRef{a, err == nil}, err
}

func sha8(b []byte) string {
	if len(b) > 8 {
		b = b[:8]
	}
	return hex.EncodeToString(b)
}

func assetURL(base, kind string, a assetRef, variant string) *string {
	if !a.ok {
		return nil
	}
	u := base + kind + "?v=" + sha8(a.row.Sha256)
	if variant != "" {
		u += "&variant=" + variant
	}
	return &u
}

func tokenSet(color string) (gen.BrandTokenSet, branding.Derived) {
	d := branding.Derive(color)
	conv := func(t branding.Tokens) gen.BrandTokens {
		return gen.BrandTokens{ActionBg: t.ActionBg, ActionFg: t.ActionFg, Link: t.Link, SelectionBg: t.SelectionBg,
			SelectionFg: t.SelectionFg, AdditionalProperties: map[string]string{"action_bg_hover": t.ActionBgHover, "border": t.Border}}
	}
	return gen.BrandTokenSet{Light: conv(d.Light), Dark: conv(d.Dark)}, d
}

func nullText(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

// brandingBody renders a state row. base selects the published or the draft
// asset endpoints.
func (s *Server) brandingBody(ctx context.Context, q *sqlc.Queries, st sqlc.AppBrandingState, base, version string) (gen.Branding, branding.Derived, error) {
	logo, err := s.assetOf(ctx, q, st.LogoAssetID)
	if err != nil {
		return gen.Branding{}, branding.Derived{}, err
	}
	dark, err := s.assetOf(ctx, q, st.LogoDarkAssetID)
	if err != nil {
		return gen.Branding{}, branding.Derived{}, err
	}
	fav, err := s.assetOf(ctx, q, st.FaviconAssetID)
	if err != nil {
		return gen.Branding{}, branding.Derived{}, err
	}
	word, err := s.assetOf(ctx, q, st.WordmarkAssetID)
	if err != nil {
		return gen.Branding{}, branding.Derived{}, err
	}
	wordDark, err := s.assetOf(ctx, q, st.WordmarkDarkAssetID)
	if err != nil {
		return gen.Branding{}, branding.Derived{}, err
	}
	toks, d := tokenSet(st.BrandColor)
	out := gen.Branding{CompanyName: st.CompanyName, BrandColor: st.BrandColor, Tagline: nullText(st.Tagline),
		SupportEmail: nullText(st.SupportEmail), SupportPhone: nullText(st.SupportPhone), Tokens: toks, Version: version,
		LogoUrl: assetURL(base, "logo", logo, ""), LogoDarkUrl: assetURL(base, "logo_dark", dark, ""),
		WordmarkUrl: assetURL(base, "wordmark", word, ""), WordmarkDarkUrl: assetURL(base, "wordmark_dark", wordDark, "")}
	if fav.ok {
		if fav.row.MimeType == "image/svg+xml" {
			out.FaviconUrl = assetURL(base, "favicon", fav, "")
		} else {
			out.FaviconUrl = assetURL(base, "favicon", fav, "ico")
			out.AppleTouchIconUrl = assetURL(base, "favicon", fav, "apple-touch")
		}
	}
	return out, d, nil
}

func checksOf(d branding.Derived) ([]gen.ContrastCheck, []gen.BrandAdjustment) {
	cs := make([]gen.ContrastCheck, 0, len(d.Checks))
	for _, c := range d.Checks {
		cs = append(cs, gen.ContrastCheck{Role: c.Role, Foreground: c.Foreground, Background: c.Background,
			Ratio: float32(c.Ratio), Level: gen.ContrastCheckLevel(c.Level), Passes: c.Passes})
	}
	as := make([]gen.BrandAdjustment, 0, len(d.Adjustments))
	for _, a := range d.Adjustments {
		as = append(as, gen.BrandAdjustment{Token: a.Token, From: a.From, To: a.To, Message: a.Message})
	}
	return cs, as
}

func (s *Server) publishedBody(ctx context.Context, q *sqlc.Queries) (gen.Branding, sqlc.AppBrandingState, error) {
	st, _, err := brandingState(ctx, q, "published")
	if err != nil {
		return gen.Branding{}, st, err
	}
	b, _, err := s.brandingBody(ctx, q, st, assetBase, strconv.Itoa(int(st.Version)))
	return b, st, err
}

func (s *Server) draftView(ctx context.Context, q *sqlc.Queries, st sqlc.AppBrandingState) (gen.BrandingDraftView, error) {
	b, d, err := s.brandingBody(ctx, q, st, draftAssetBase, "draft")
	if err != nil {
		return gen.BrandingDraftView{}, err
	}
	cs, as := checksOf(d)
	return gen.BrandingDraftView{CompanyName: b.CompanyName, BrandColor: b.BrandColor, Tagline: b.Tagline, SupportEmail: b.SupportEmail,
		SupportPhone: b.SupportPhone, EmailFooter: nullText(st.EmailFooter), LogoUrl: b.LogoUrl, LogoDarkUrl: b.LogoDarkUrl,
		WordmarkUrl: b.WordmarkUrl, WordmarkDarkUrl: b.WordmarkDarkUrl,
		FaviconUrl: b.FaviconUrl, AppleTouchIconUrl: b.AppleTouchIconUrl, Tokens: b.Tokens, Version: b.Version,
		ContrastChecks: &cs, Adjustments: &as}, nil
}

func (s *Server) adminBody(ctx context.Context, q *sqlc.Queries) (gen.BrandingAdmin, error) {
	pub, pst, err := s.publishedBody(ctx, q)
	if err != nil {
		return gen.BrandingAdmin{}, err
	}
	out := gen.BrandingAdmin{Published: pub, EmailFooter: nullText(pst.EmailFooter)}
	dst, ok, err := brandingState(ctx, q, "draft")
	if err != nil {
		return out, err
	}
	if ok {
		v, err := s.draftView(ctx, q, dst)
		if err != nil {
			return out, err
		}
		out.Draft, out.HasUnpublishedChanges = &v, true
	}
	return out, nil
}

// ------------------------------------------------------------- public reads

type brandingResp struct {
	body        gen.Branding
	etag        string
	notModified bool
}

func (r brandingResp) VisitGetBrandingResponse(w http.ResponseWriter) error {
	w.Header().Set("ETag", r.etag)
	w.Header().Set("Cache-Control", "public, no-cache")
	if r.notModified {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	return gen.GetBranding200JSONResponse(r.body).VisitGetBrandingResponse(w)
}

func etagMatches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == etag || t == "*" {
			return true
		}
	}
	return false
}

// GetBranding implements GET /branding.
func (s *Server) GetBranding(ctx context.Context, req gen.GetBrandingRequestObject) (gen.GetBrandingResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "branding", 600, time.Minute); err != nil {
		return nil, err
	}
	body, _, err := s.publishedBody(ctx, s.q)
	if err != nil {
		return nil, mapErr(err)
	}
	sum := sha256.Sum256(mustJSON(body))
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	return brandingResp{body: body, etag: etag, notModified: req.Params.IfNoneMatch != nil && etagMatches(*req.Params.IfNoneMatch, etag)}, nil
}

// assetResp serves image bytes with the hardening headers: sandboxed CSP,
// nosniff, and an ETag. It implements both asset response interfaces.
type assetResp struct {
	mime, etag, cache string
	data              []byte
}

func (r assetResp) write(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", r.mime)
	h.Set("Content-Length", strconv.Itoa(len(r.data)))
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", r.cache)
	h.Set("ETag", r.etag)
	w.WriteHeader(http.StatusOK)
	_, err := io.Copy(w, bytes.NewReader(r.data))
	return err
}

func (r assetResp) VisitGetBrandingAssetResponse(w http.ResponseWriter) error      { return r.write(w) }
func (r assetResp) VisitGetDraftBrandingAssetResponse(w http.ResponseWriter) error { return r.write(w) }

func assetKindID(st sqlc.AppBrandingState, kind string) pgtype.UUID {
	switch kind {
	case "logo":
		return st.LogoAssetID
	case "logo_dark":
		return st.LogoDarkAssetID
	case "favicon":
		return st.FaviconAssetID
	case "wordmark":
		return st.WordmarkAssetID
	case "wordmark_dark":
		return st.WordmarkDarkAssetID
	}
	return pgtype.UUID{}
}

func assetPath(key pgtype.UUID) (string, error) {
	dir := settingsConfig().BrandingDir
	if dir == "" {
		return "", unavailable()
	}
	return filepath.Join(dir, ids.String(key)), nil
}

// loadAsset resolves (state, kind, variant) to bytes. A missing asset or
// variant is 404.
func (s *Server) loadAsset(ctx context.Context, st sqlc.AppBrandingState, kind, variant string) (assetResp, string, error) {
	orig, err := s.assetOf(ctx, s.q, assetKindID(st, kind))
	if err != nil {
		return assetResp{}, "", mapErr(err)
	}
	if !orig.ok {
		return assetResp{}, "", errNotFound()
	}
	row := orig.row
	if variant != "original" {
		if row.MimeType == "image/svg+xml" {
			if variant == "ico" || variant == "apple-touch" {
				return assetResp{}, "", errNotFound()
			}
		} else if row, err = s.q.GetBrandingAssetVariant(ctx, sqlc.GetBrandingAssetVariantParams{Kind: kind, Variant: variant, Sha256: orig.row.Sha256}); err != nil {
			return assetResp{}, "", mapErr(err)
		}
	}
	p, err := assetPath(row.StorageKey)
	if err != nil {
		return assetResp{}, "", err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		s.core.logger().Error("branding asset file missing", "asset", ids.String(row.ID), "err", err)
		return assetResp{}, "", errNotFound()
	}
	sum := sha256.Sum256(data)
	return assetResp{mime: row.MimeType, data: data, etag: `"` + hex.EncodeToString(sum[:12]) + `"`}, sha8(orig.row.Sha256), nil
}

func variantOf(v *gen.AssetVariant) string {
	if v == nil || *v == "" {
		return "original"
	}
	return string(*v)
}

// GetBrandingAsset implements GET /branding/assets/{kind}.
func (s *Server) GetBrandingAsset(ctx context.Context, req gen.GetBrandingAssetRequestObject) (gen.GetBrandingAssetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	if err := s.publicLimit(ctx, "branding-asset", 600, time.Minute); err != nil {
		return nil, err
	}
	st, _, err := brandingState(ctx, s.q, "published")
	if err != nil {
		return nil, mapErr(err)
	}
	resp, hash, err := s.loadAsset(ctx, st, string(req.Kind), variantOf(req.Params.Variant))
	if err != nil {
		return nil, err
	}
	resp.cache = "public, max-age=300"
	if req.Params.V != nil && *req.Params.V == hash {
		resp.cache = immutableCache
	}
	return resp, nil
}

// GetDraftBrandingAsset implements GET /admin/branding/assets/{kind}.
func (s *Server) GetDraftBrandingAsset(ctx context.Context, req gen.GetDraftBrandingAssetRequestObject) (gen.GetDraftBrandingAssetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	st, ok, err := brandingState(ctx, s.q, "draft")
	if err == nil && !ok {
		st, _, err = brandingState(ctx, s.q, "published")
	}
	if err != nil {
		return nil, mapErr(err)
	}
	resp, _, err := s.loadAsset(ctx, st, string(req.Kind), variantOf(req.Params.Variant))
	if err != nil {
		return nil, err
	}
	resp.cache = "private, no-store"
	return resp, nil
}

// ------------------------------------------------------------- admin reads

// GetBrandingAdmin implements GET /admin/branding.
func (s *Server) GetBrandingAdmin(ctx context.Context, _ gen.GetBrandingAdminRequestObject) (gen.GetBrandingAdminResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	out, err := s.adminBody(ctx, s.q)
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.GetBrandingAdmin200JSONResponse(out), nil
}

// PreviewBranding implements POST /admin/branding/preview.
func (s *Server) PreviewBranding(ctx context.Context, req gen.PreviewBrandingRequestObject) (gen.PreviewBrandingResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	if req.Body == nil || !branding.ValidColor(req.Body.BrandColor) {
		return nil, validation("brand_color", "invalid_color", "must be a colour such as #2563EB")
	}
	toks, d := tokenSet(strings.ToUpper(req.Body.BrandColor))
	cs, as := checksOf(d)
	return gen.PreviewBranding200JSONResponse(gen.BrandingPreview{Tokens: toks, ContrastChecks: cs, Adjustments: as}), nil
}

// ------------------------------------------------------------- draft writes

func actorUUID(ctx context.Context) pgtype.UUID {
	id, _ := ids.Parse(authnUserID(ctx))
	return id
}

// draftOrClone returns the draft row, or a copy of the published state when
// no draft exists yet.
func draftOrClone(ctx context.Context, q *sqlc.Queries) (sqlc.AppBrandingState, error) {
	d, ok, err := brandingState(ctx, q, "draft")
	if err != nil || ok {
		return d, err
	}
	p, _, err := brandingState(ctx, q, "published")
	p.State = "draft"
	return p, err
}

func saveDraft(ctx context.Context, q *sqlc.Queries, d sqlc.AppBrandingState, by pgtype.UUID) (sqlc.AppBrandingState, error) {
	return q.UpsertBrandingState(ctx, sqlc.UpsertBrandingStateParams{State: "draft", CompanyName: d.CompanyName, Tagline: d.Tagline,
		SupportEmail: d.SupportEmail, SupportPhone: d.SupportPhone, EmailFooter: d.EmailFooter, BrandColor: d.BrandColor,
		LogoAssetID: d.LogoAssetID, LogoDarkAssetID: d.LogoDarkAssetID, FaviconAssetID: d.FaviconAssetID,
		WordmarkAssetID: d.WordmarkAssetID, WordmarkDarkAssetID: d.WordmarkDarkAssetID, UpdatedBy: by})
}

// optText applies an optional nullable text field: nil leaves it, "" clears.
func optText(v *string, cur pgtype.Text, field string, max int, errs *vErrs, check func(string) bool) pgtype.Text {
	if v == nil {
		return cur
	}
	t := strings.TrimSpace(*v)
	if t == "" {
		return pgtype.Text{}
	}
	if len(t) > max || strings.ContainsAny(t, "\x00") {
		errs.add(field, "too_long", fmt.Sprintf("at most %d characters", max))
	} else if check != nil && !check(t) {
		errs.add(field, "invalid_value", "invalid value")
	}
	return pgtype.Text{String: t, Valid: true}
}

// UpdateBrandingDraft implements PUT /admin/branding/draft.
func (s *Server) UpdateBrandingDraft(ctx context.Context, req gen.UpdateBrandingDraftRequestObject) (gen.UpdateBrandingDraftResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, validation("body", "required", "request body is required")
	}
	b := req.Body
	var view gen.BrandingDraftView
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		d, err := draftOrClone(ctx, q)
		if err != nil {
			return err
		}
		var errs vErrs
		if b.CompanyName != nil {
			n := strings.TrimSpace(*b.CompanyName)
			switch {
			case n == "" || len(n) > 100:
				errs.add("company_name", "invalid_value", "1 to 100 characters")
			case strings.Contains(strings.ToLower(n), "sftpgo"):
				errs.add("company_name", "invalid_value", "the product name must not contain SFTPGo (trademark)")
			}
			d.CompanyName = n
		}
		if b.BrandColor != nil {
			if !branding.ValidColor(*b.BrandColor) {
				errs.add("brand_color", "invalid_color", "must be a colour such as #2563EB")
			}
			d.BrandColor = strings.ToUpper(*b.BrandColor)
		}
		d.Tagline = optText(b.Tagline, d.Tagline, "tagline", 200, &errs, nil)
		d.SupportEmail = optText(b.SupportEmail, d.SupportEmail, "support_email", 254, &errs, func(v string) bool {
			a, err := mail.ParseAddress(v)
			return err == nil && a.Address == v
		})
		d.SupportPhone = optText(b.SupportPhone, d.SupportPhone, "support_phone", 40, &errs, nil)
		d.EmailFooter = optText(b.EmailFooter, d.EmailFooter, "email_footer", 1000, &errs, nil)
		if len(errs) > 0 {
			return fieldsProblem(errs)
		}
		saved, err := saveDraft(ctx, q, d, actorUUID(ctx))
		if err != nil {
			return err
		}
		view, err = s.draftView(ctx, q, saved)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.UpdateBrandingDraft200JSONResponse(view), nil
}

// DiscardBrandingDraft implements DELETE /admin/branding/draft.
func (s *Server) DiscardBrandingDraft(ctx context.Context, _ gen.DiscardBrandingDraftRequestObject) (gen.DiscardBrandingDraftResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	if _, err := s.q.DeleteBrandingState(ctx, "draft"); err != nil {
		return nil, mapErr(err)
	}
	return gen.DiscardBrandingDraft204Response{}, nil
}

// DeleteBrandingAsset implements DELETE /admin/branding/assets/{kind}.
func (s *Server) DeleteBrandingAsset(ctx context.Context, req gen.DeleteBrandingAssetRequestObject) (gen.DeleteBrandingAssetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		d, err := draftOrClone(ctx, q)
		if err != nil {
			return err
		}
		switch req.Kind {
		case "logo":
			d.LogoAssetID = pgtype.UUID{}
		case "logo_dark":
			d.LogoDarkAssetID = pgtype.UUID{}
		case "favicon":
			d.FaviconAssetID = pgtype.UUID{}
		case "wordmark":
			d.WordmarkAssetID = pgtype.UUID{}
		case "wordmark_dark":
			d.WordmarkDarkAssetID = pgtype.UUID{}
		default:
			return errNotFound()
		}
		_, err = saveDraft(ctx, q, d, actorUUID(ctx))
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.DeleteBrandingAsset204Response{}, nil
}

// UploadBrandingAsset implements PUT /admin/branding/assets/{kind}.
func (s *Server) UploadBrandingAsset(ctx context.Context, req gen.UploadBrandingAssetRequestObject) (gen.UploadBrandingAssetResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	kind := string(req.Kind)
	if req.Body == nil {
		return nil, validation("file", "required", "a multipart body with a file part is required")
	}
	dir := settingsConfig().BrandingDir
	if dir == "" {
		return nil, unavailable()
	}
	var data []byte
	for {
		part, err := req.Body.NextPart()
		if err == io.EOF {
			return nil, validation("file", "required", "the file part is missing")
		}
		if err != nil {
			return nil, validation("file", "invalid", "malformed multipart body")
		}
		if part.FormName() != "file" {
			continue
		}
		data, err = io.ReadAll(io.LimitReader(part, branding.MaxRasterBytes+1))
		if err != nil {
			return nil, validation("file", "invalid", "malformed multipart body")
		}
		break
	}
	if len(data) > branding.MaxRasterBytes {
		return nil, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"}
	}
	proc, err := branding.Process(kind, data)
	switch {
	case errors.Is(err, branding.ErrTooLarge):
		return nil, &ProblemError{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"}
	case errors.Is(err, branding.ErrUnsupported):
		return nil, &ProblemError{Status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type",
			Detail: "Upload an SVG, PNG or JPEG image."}
	case errors.Is(err, branding.ErrRejected):
		return nil, validation("file", "rejected", strings.TrimPrefix(err.Error(), "branding: file rejected: "))
	case err != nil:
		return nil, mapErr(err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, mapErr(err)
	}
	type stored struct {
		key  pgtype.UUID
		v    branding.Variant
		path string
	}
	var files []stored
	cleanup := func() {
		for _, f := range files {
			_ = os.Remove(f.path)
		}
	}
	for _, v := range proc.Variants {
		key := ids.NewUUID()
		p := filepath.Join(dir, ids.String(key))
		if err := os.WriteFile(p, v.Data, 0o640); err != nil {
			cleanup()
			return nil, mapErr(err)
		}
		files = append(files, stored{key, v, p})
	}
	var view gen.BrandingDraftView
	err = s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		var origID pgtype.UUID
		for _, f := range files {
			id := ids.NewUUID()
			if _, err := q.InsertBrandingAsset(ctx, sqlc.InsertBrandingAssetParams{ID: id, Kind: kind, Variant: f.v.Name, StorageKey: f.key,
				MimeType: f.v.Mime, Width: pgtype.Int4{Int32: int32(f.v.Width), Valid: f.v.Width > 0},
				Height: pgtype.Int4{Int32: int32(f.v.Height), Valid: f.v.Height > 0}, Sha256: proc.SHA256, CreatedBy: actorUUID(ctx)}); err != nil {
				return err
			}
			if f.v.Name == "original" {
				origID = id
			}
		}
		d, err := draftOrClone(ctx, q)
		if err != nil {
			return err
		}
		switch kind {
		case "logo":
			d.LogoAssetID = origID
		case "logo_dark":
			d.LogoDarkAssetID = origID
		case "favicon":
			d.FaviconAssetID = origID
		case "wordmark":
			d.WordmarkAssetID = origID
		case "wordmark_dark":
			d.WordmarkDarkAssetID = origID
		default:
			return errNotFound()
		}
		saved, err := saveDraft(ctx, q, d, actorUUID(ctx))
		if err != nil {
			return err
		}
		view, err = s.draftView(ctx, q, saved)
		return err
	})
	if err != nil {
		cleanup()
		return nil, mapErr(err)
	}
	return gen.UploadBrandingAsset200JSONResponse(view), nil
}

// PublishBranding implements POST /admin/branding/publish.
func (s *Server) PublishBranding(ctx context.Context, _ gen.PublishBrandingRequestObject) (gen.PublishBrandingResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	if _, err := s.requireCapability(ctx, authz.CapBrandingManage); err != nil {
		return nil, err
	}
	var out gen.BrandingAdmin
	err := s.tx(ctx, func(tx pgx.Tx) error {
		q := store.Queries(tx)
		draft, ok, err := brandingState(ctx, q, "draft")
		if err != nil {
			return err
		}
		if !ok {
			return validation("draft", "nothing_to_publish", "there are no unpublished changes")
		}
		prev, _, err := brandingState(ctx, q, "published")
		if err != nil {
			return err
		}
		pub, err := q.PublishBranding(ctx, actorUUID(ctx))
		if err != nil {
			return err
		}
		if _, err := q.DeleteBrandingState(ctx, "draft"); err != nil {
			return err
		}
		_ = draft
		if err = s.writeAudit(ctx, tx, auditlog.New(ctx, "admin.branding.changed", audit.OutcomeSuccess,
			auditlog.Object("branding", "", pub.CompanyName),
			auditlog.Meta("fields", brandingChangedFields(prev, pub)),
			auditlog.Previous(brandingAuditValue(prev)), auditlog.NewValue(brandingAuditValue(pub)))); err != nil {
			return err
		}
		out, err = s.adminBody(ctx, q)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return gen.PublishBranding200JSONResponse(out), nil
}

func brandingAuditValue(st sqlc.AppBrandingState) map[string]any {
	asset := func(id pgtype.UUID) string {
		if !id.Valid {
			return ""
		}
		return ids.String(id)
	}
	return map[string]any{"company_name": st.CompanyName, "brand_color": st.BrandColor, "tagline": st.Tagline.String,
		"support_email": st.SupportEmail.String, "support_phone": st.SupportPhone.String, "email_footer": st.EmailFooter.String,
		"logo_asset": asset(st.LogoAssetID), "logo_dark_asset": asset(st.LogoDarkAssetID), "favicon_asset": asset(st.FaviconAssetID),
		"wordmark_asset": asset(st.WordmarkAssetID), "wordmark_dark_asset": asset(st.WordmarkDarkAssetID)}
}

func brandingChangedFields(a, b sqlc.AppBrandingState) []string {
	am, bm := brandingAuditValue(a), brandingAuditValue(b)
	out := []string{}
	for _, k := range []string{"company_name", "brand_color", "tagline", "support_email", "support_phone", "email_footer", "logo_asset", "logo_dark_asset", "favicon_asset", "wordmark_asset", "wordmark_dark_asset"} {
		if am[k] != bm[k] {
			out = append(out, k)
		}
	}
	return out
}
