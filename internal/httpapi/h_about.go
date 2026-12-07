// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"strings"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
	"github.com/paulmataruso/easyftp/internal/version"
)

const (
	aboutRepo       = "https://github.com/paulmataruso/EasyFTP"
	aboutSFTPGoVer  = "2.7.6"
	aboutLicenseURL = "https://www.gnu.org/licenses/agpl-3.0.html"
)

var aboutComponents = []struct{ name, usedFor, license string }{
	{"Inter", "Typeface", "SIL Open Font License 1.1"},
	{"Lucide", "Icons", "ISC License"},
	{"PostgreSQL", "Database", "PostgreSQL License"},
	{"Caddy", "Web server and automatic HTTPS", "Apache-2.0"},
	{"React", "Web interface", "MIT"},
	{"TanStack Router and Query", "Web interface", "MIT"},
	{"openapi-fetch", "Web interface", "MIT"},
	{"tus-js-client", "Resumable uploads", "MIT"},
	{"Go standard library and golang.org/x", "Server", "BSD-3-Clause"},
	{"pgx", "Database driver", "MIT"},
	{"ClamAV", "Optional virus scanning, runs as a separate program", "GPL-2.0"},
}

// sourceURL is the offer of the complete corresponding source of the running
// version (AGPL-3.0 section 13): the configured URL, else the repository at
// the build commit or release tag.
func sourceURL() string {
	if u := strings.TrimSpace(settingsConfig().SourceURL); u != "" {
		return u
	}
	switch {
	case version.Commit != "" && version.Commit != "unknown":
		return aboutRepo + "/tree/" + version.Commit
	case version.Version != "" && version.Version != "dev":
		return aboutRepo + "/tree/" + version.Version
	}
	return aboutRepo
}

// GetAbout implements GET /about.
func (s *Server) GetAbout(ctx context.Context, _ gen.GetAboutRequestObject) (gen.GetAboutResponseObject, error) {
	if s.core == nil {
		return nil, gen.ErrNotImplemented
	}
	Public(ctx)
	out := gen.AboutInfo{ProductName: "EasyFTP", Version: version.Version}
	if version.Commit != "" && version.Commit != "unknown" {
		c := version.Commit
		out.BuildCommit = &c
	}
	out.License.Spdx = "AGPL-3.0-only"
	out.License.SourceUrl = sourceURL()
	lu := aboutLicenseURL
	out.License.LicenseUrl = &lu
	out.Sftpgo.Version = aboutSFTPGoVer
	out.Sftpgo.SourceUrl = "https://github.com/drakkan/sftpgo/tree/v" + aboutSFTPGoVer
	att := "File transfer powered by SFTPGo " + aboutSFTPGoVer + " by Nicola Murino and contributors, used unmodified and licensed under the AGPL-3.0-only with additional terms. SFTPGo is a trademark of Nicola Murino. EasyFTP is independent of the SFTPGo project and is not affiliated with, endorsed by or sponsored by it."
	out.Sftpgo.Attribution = &att
	for _, c := range aboutComponents {
		out.Components = append(out.Components, struct {
			License string `json:"license"`
			Name    string `json:"name"`
			UsedFor string `json:"used_for"`
		}{c.license, c.name, c.usedFor})
	}
	n := aboutRepo + "/blob/main/THIRD_PARTY_NOTICES.md"
	out.NoticesUrl = &n
	return gen.GetAbout200JSONResponse(out), nil
}
