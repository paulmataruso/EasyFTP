// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/platform/config"
	"github.com/paulmataruso/easyftp/internal/version"
)

// Server implements gen.StrictServerInterface. It embeds gen.Unimplemented so
// every operation answers 501 not_implemented until a phase replaces it:
// add a method with the same name and signature on *Server (or on a type
// embedded in it) and it takes over.
type Server struct {
	gen.Unimplemented
	tlsMode string
	log     *slog.Logger
	*core   // nil on the bare stub; set by NewApp

	signBusy sync.Map     // signature request ids being signed right now
	signDocs atomic.Int32 // public signing documents being sent right now

	encSealing atomic.Int32 // files being encrypted right now
	encSending atomic.Int32 // ciphertext downloads in progress
}

var _ gen.StrictServerInterface = (*Server)(nil)

// GetMeta implements GET /api/v1/meta (public).
func (s *Server) GetMeta(ctx context.Context, _ gen.GetMetaRequestObject) (gen.GetMetaResponseObject, error) {
	Public(ctx)
	api := "v1"
	reset := false
	if s.core != nil {
		ok, err := s.core.emailConfigured(ctx)
		if err != nil {
			return nil, err
		}
		reset = ok
	}
	return gen.GetMeta200JSONResponse{
		Version:                version.Version,
		TlsMode:                gen.TlsMode(s.tlsMode),
		InsecureTransport:      s.tlsMode == config.TLSHTTP,
		ApiVersion:             &api,
		PasswordResetAvailable: &reset,
	}, nil
}
