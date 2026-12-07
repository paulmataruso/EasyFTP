// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"context"
	"slices"
	"testing"

	"github.com/paulmataruso/easyftp/internal/httpapi/gen"
)

func (e *clientsEnv) protocolsOf(userID string) []string {
	e.t.Helper()
	var p []string
	if err := e.pool.QueryRow(context.Background(), `SELECT allowed_protocols FROM app.users WHERE id=$1`, mustPG(userID)).Scan(&p); err != nil {
		e.t.Fatal(err)
	}
	slices.Sort(p)
	return p
}

func wantProtocols(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s: protocols %v, want %v", what, got, want)
	}
}

// A master holds the client's full protocol set on every path that creates or
// promotes one; widening the client reaches the master but not the members.
func TestClientMasterHoldsClientProtocols(t *testing.T) {
	e := clientsSetup(t)
	rec := e.admin.do("POST", "/admin/clients", map[string]any{"name": "Proto Co", "allowed_protocols": []string{"sftp", "ftps"},
		"master": map[string]any{"email": "m@proto.test", "display_name": "M"}})
	expect(t, rec, 201, "")
	var d clientsDoc
	clientsJSON(t, rec, &d)
	cid := d.ID
	master1 := d.Master.ID
	wantProtocols(t, "new client master", e.protocolsOf(master1), "ftps", "sftp")

	// Admin-created member: omitted -> the client's set; explicit -> as given (within the client's set).
	path := "/admin/clients/" + cid + "/users"
	rec = e.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("alice@proto.test"), DisplayName: "A"})
	expect(t, rec, 201, "")
	memA := usersDecode[gen.UserDetail](t, rec).Id.String()
	wantProtocols(t, "member default", e.protocolsOf(memA), "ftps", "sftp")
	rec = e.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("bobby@proto.test"), DisplayName: "B", AllowedProtocols: &[]gen.Protocol{"sftp"}})
	expect(t, rec, 201, "")
	memB := usersDecode[gen.UserDetail](t, rec).Id.String()
	wantProtocols(t, "member explicit", e.protocolsOf(memB), "sftp")
	expect(t, e.admin.do("POST", path, gen.CreateClientUserRequest{Email: ptr("carol@proto.test"), DisplayName: "C", AllowedProtocols: &[]gen.Protocol{"webdav"}}), 400, "validation_failed")

	// Widening the client: master gains the new protocol, members keep theirs.
	expect(t, e.admin.do("PATCH", "/admin/clients/"+cid, map[string]any{"allowed_protocols": []string{"sftp", "ftps", "webdav"}}), 200, "")
	wantProtocols(t, "master after widen", e.protocolsOf(master1), "ftps", "sftp", "webdav")
	wantProtocols(t, "member A after widen", e.protocolsOf(memA), "ftps", "sftp")
	wantProtocols(t, "member B after widen", e.protocolsOf(memB), "sftp")

	// Replacing the master with an existing (narrowed) member: the member gets the full set.
	e.clientsActivate(memB)
	expect(t, e.admin.do("PUT", "/admin/clients/"+cid+"/master", map[string]any{"existing_user_id": memB, "password": strongPW}), 200, "")
	wantProtocols(t, "promoted member", e.protocolsOf(memB), "ftps", "sftp", "webdav")

	// ... and with a new person.
	rec = e.admin.do("PUT", "/admin/clients/"+cid+"/master", map[string]any{"new_master": map[string]any{"email": "n@proto.test", "display_name": "N"}, "password": strongPW})
	expect(t, rec, 200, "")
	var d2 clientsDoc
	clientsJSON(t, rec, &d2)
	wantProtocols(t, "new person master", e.protocolsOf(d2.Master.ID), "ftps", "sftp", "webdav")
}
