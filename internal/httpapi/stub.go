package httpapi

import (
	"context"
	"log/slog"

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
}

var _ gen.StrictServerInterface = (*Server)(nil)

// GetMeta implements GET /api/v1/meta (public).
func (s *Server) GetMeta(context.Context, gen.GetMetaRequestObject) (gen.GetMetaResponseObject, error) {
	api := "v1"
	return gen.GetMeta200JSONResponse{
		Version:           version.Version,
		TlsMode:           gen.TlsMode(s.tlsMode),
		InsecureTransport: s.tlsMode == config.TLSHTTP,
		ApiVersion:        &api,
	}, nil
}
