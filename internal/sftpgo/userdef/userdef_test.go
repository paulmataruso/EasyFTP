// SPDX-License-Identifier: AGPL-3.0-only

package userdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

var (
	pFull   = []Permission{PermList, PermDownload, PermUpload, PermOverwrite, PermCreateDir, PermRename, PermDelete, PermCopy, PermShare}
	pContr  = []Permission{PermList, PermDownload, PermUpload, PermOverwrite, PermCreateDir, PermRename, PermCopy, PermShare}
	pRO     = []Permission{PermList, PermDownload, PermShare}
	pUpOnly = []Permission{PermUpload, PermCreateDir}
	allProt = []Protocol{ProtoSFTP, ProtoFTPS, ProtoWebDAV}
)

func base(name string, st Status, protos []Protocol, projs ...Project) Input {
	return Input{
		UserID: "3f9c1a2e-0000-4000-8000-000000000001", Username: name,
		ClientID: "c0d1", PolicyRev: 42, Status: st, Protocols: protos, Projects: projs,
	}
}

func proj(id, name, key string, perms []Permission) Project {
	return Project{ID: id, Name: name, StorageKey: key, Permissions: perms}
}

func cases() map[string]Input {
	k1 := "7b1e0c52-1111-4111-8111-000000000001"
	k2 := "a44d9e10-2222-4222-8222-000000000002"
	k3 := "b55e0f21-3333-4333-8333-000000000003"
	narrowed := proj("p1", "Riverside Tower", k1, pFull)
	narrowed.QuotaBytes = 107374182400
	narrowed.Rules = []FolderRule{
		{Path: "/Contract Documents", Allowed: []Permission{PermList, PermDownload}},
		{Path: "/Contract Documents/Signed", Allowed: []Permission{PermList}},
		{Path: "/Site Photos", Allowed: []Permission{PermList, PermDownload, PermUpload, PermShare}},
	}
	a, b := proj("11111111-aaaa", "Bridge", k1, pFull), proj("22222222-bbbb", "bridge", k2, pRO)
	a.Code, b.Code = "HB", "HB"
	c := proj("33333333-cccc", "BRIDGE", k3, pContr)
	adm1 := proj("p1", "Tower", k1, pFull)
	adm1.Group = "Acme"
	adm2 := proj("p2", "Internal Stuff", k2, pFull)
	adm2.Group = "_Internal"
	adm3 := proj("p3", "acme", k3, pRO) // collides with group "Acme"
	return map[string]Input{
		"read_only":     base("u-ro", StatusActive, allProt, proj("p1", "Riverside Tower", k1, pRO)),
		"contributor":   base("u-contrib", StatusActive, allProt, proj("p1", "Riverside Tower", k1, pContr)),
		"full":          base("u-full", StatusActive, allProt, narrowed),
		"upload_only":   base("u-up", StatusActive, []Protocol{ProtoSFTP}, proj("p1", "Drop Box", k1, pUpOnly)),
		"multi_project": base("u-multi", StatusActive, allProt, proj("p1", "Riverside Tower", k1, pFull), proj("p2", "Harbour Bridge (HB)", k2, pRO)),
		"collisions":    base("u-coll", StatusActive, allProt, c, b, a),
		"admin_groups":  base("u-admin", StatusActive, allProt, adm1, adm2, adm3),
		"plain_ftp":     base("u-ftp", StatusActive, []Protocol{ProtoFTP, ProtoFTPS}, proj("p1", "A", k1, pFull)),
		"no_projects":   base("u-none", StatusActive, allProt),
		"sanitize":      base("u-san", StatusActive, allProt, proj("p1", `Q1: "Plan" <A/B>? `, k1, pFull), proj("p2", "CON", k2, pRO), proj("p3", "...", k3, pRO)),
		"ip_and_limits": func() Input {
			in := base("u-lim", StatusActive, []Protocol{ProtoWebDAV}, proj("p1", "X", k1, pFull))
			in.AllowedIPs = []string{"203.0.113.0/24", "198.51.100.0/24"}
			in.MaxUploadFileSize = 10737418240
			in.CacheTimeSeconds = -1
			return in
		}(),
	}
}

func TestGolden(t *testing.T) {
	for name, in := range cases() {
		t.Run(name, func(t *testing.T) {
			u, err := Compile(in)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := u.JSON()
			if err != nil {
				t.Fatal(err)
			}
			h, _ := u.Hash()
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, raw, "", "  "); err != nil {
				t.Fatal(err)
			}
			got := append(pretty.Bytes(), '\n')
			got = append(got, []byte("sha256:"+h+"\n")...)
			path := filepath.Join("testdata", name+".golden")
			if *update {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("golden mismatch for %s:\n%s", name, got)
			}
		})
	}
}

func TestDeniedInputs(t *testing.T) {
	k := "7b1e0c52-1111-4111-8111-000000000001"
	cases := map[string]Input{
		"suspended":    base("u", StatusSuspended, allProt, proj("p", "A", k, pFull)),
		"empty_status": base("u", "", allProt),
		"no_protocols": base("u", StatusActive, nil, proj("p", "A", k, pFull)),
	}
	for n, in := range cases {
		t.Run(n, func(t *testing.T) {
			u, err := Compile(in)
			if !errors.Is(err, ErrDenied) || u != nil {
				t.Fatalf("want ErrDenied, got %v %v", u, err)
			}
			body, _, err := ExternalAuthResponse(in)
			if !errors.Is(err, ErrDenied) || body != nil {
				t.Fatalf("auth response must be denied, got %q %v", body, err)
			}
		})
	}
}

func TestInvalidInputs(t *testing.T) {
	good := proj("p", "A", "7b1e0c52", pFull)
	bad := map[string]Input{
		"bad key":      base("u", StatusActive, allProt, proj("p", "A", "../etc", pFull)),
		"dup key":      base("u", StatusActive, allProt, good, proj("q", "B", "7b1e0c52", pFull)),
		"bad perm":     base("u", StatusActive, allProt, proj("p", "A", "k1", []Permission{"chmod"})),
		"bad username": base("a/b", StatusActive, allProt, good),
		"bad protocol": base("u", StatusActive, []Protocol{"scp"}, good),
		"rule dotdot": base("u", StatusActive, allProt, func() Project {
			p := good
			p.Rules = []FolderRule{{Path: "/a/../b", Allowed: nil}}
			return p
		}()),
	}
	for n, in := range bad {
		if _, err := Compile(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", n, err)
		}
	}
}

func TestInvariants(t *testing.T) {
	for name, in := range cases() {
		u, err := Compile(in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := u.JSON()
		s := string(raw)
		if strings.Contains(s, `"password"`) {
			t.Errorf("%s: password present", name)
		}
		for _, forbidden := range []string{"create_symlinks", "chmod", "chown", "chtimes", `"*"`, `"share"`} {
			if strings.Contains(s, forbidden) {
				t.Errorf("%s: forbidden %s", name, forbidden)
			}
		}
		if u.HomeDir != "/data/homes/empty" || u.Status != 1 {
			t.Errorf("%s: home/status", name)
		}
		if !strings.Contains(s, `"HTTP"`) {
			t.Errorf("%s: HTTP not denied", name)
		}
		seen := map[string]bool{}
		for _, f := range u.VirtualFolders {
			k := strings.ToLower(f.VirtualPath)
			if seen[k] {
				t.Errorf("%s: duplicate virtual path %s", name, f.VirtualPath)
			}
			seen[k] = true
			if strings.HasPrefix(f.VirtualPath, "//") || f.VirtualPath == "/" {
				t.Errorf("%s: bad vpath %q", name, f.VirtualPath)
			}
		}
	}
}

func TestDeterministicAndOrderIndependent(t *testing.T) {
	in := cases()["collisions"]
	want, _, err := ExternalAuthResponse(in)
	if err != nil {
		t.Fatal(err)
	}
	ps := in.Projects
	perms := [][]int{{0, 1, 2}, {2, 1, 0}, {1, 0, 2}, {1, 2, 0}}
	for _, p := range perms {
		in.Projects = []Project{ps[p[0]], ps[p[1]], ps[p[2]]}
		for i := 0; i < 3; i++ {
			got, _, err := ExternalAuthResponse(in)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("order %v changed output:\n%s\n%s", p, got, want)
			}
		}
	}
}

func TestHashRoundTripAndSensitivity(t *testing.T) {
	in := cases()["multi_project"]
	u, _ := Compile(in)
	h1, _ := u.Hash()
	raw, _ := u.JSON()
	// Simulate SFTPGo returning the user with extra fields and nulls.
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["id"] = 7
	m["used_quota_size"] = 99
	m["filters"].(map[string]any)["file_patterns"] = nil
	b, _ := json.Marshal(m)
	var fetched User
	if err := json.Unmarshal(b, &fetched); err != nil {
		t.Fatal(err)
	}
	h2, _ := fetched.Hash()
	if h1 != h2 {
		t.Fatalf("hash differs after round trip")
	}
	fetched.Permissions["/"] = []string{"list", "download"}
	if h3, _ := fetched.Hash(); h3 == h1 {
		t.Fatal("hash insensitive to permission change")
	}
	if len(h1) != 64 {
		t.Fatalf("hash %q", h1)
	}
}

func TestSanitizeSegment(t *testing.T) {
	long := strings.Repeat("é", 100) // 200 bytes
	cases := map[string]string{
		"Riverside Tower":     "Riverside Tower",
		`a/b\c:d*e?f"g<h>i|j`: "a-b-c-d-e-f-g-h-i-j",
		"  trailing. . ":      "trailing",
		"con":                 "con_",
		"NUL.txt":             "NUL.txt_",
		"":                    "Project",
		"..":                  "Project",
		"a\x00b\tc":           "a-b-c",
	}
	for in, want := range cases {
		if got := SanitizeSegment(in); got != want {
			t.Errorf("Sanitize(%q) = %q want %q", in, got, want)
		}
	}
	got := SanitizeSegment(long)
	if len(got) > 120 || !strings.HasPrefix(long, got) {
		t.Errorf("long: %d bytes", len(got))
	}
}

func TestRuleNarrowingCannotEscalate(t *testing.T) {
	p := proj("p", "A", "k1", pRO)
	p.Rules = []FolderRule{{Path: "/x", Allowed: []Permission{PermList, PermDownload, PermUpload, PermDelete}}}
	u, err := Compile(base("u", StatusActive, allProt, p))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(u.Permissions["/A/x"], ",")
	if got != "list,download" {
		t.Fatalf("escalated: %s", got)
	}
	// Overwrite without upload is not emitted.
	q := proj("q", "B", "k2", []Permission{PermList, PermOverwrite})
	u, _ = Compile(base("u", StatusActive, allProt, q))
	if strings.Join(u.Permissions["/B"], ",") != "list" {
		t.Fatalf("overwrite without upload: %v", u.Permissions["/B"])
	}
}

func TestEmptyPermissionProjectSkipped(t *testing.T) {
	u, err := Compile(base("u", StatusActive, allProt, proj("p", "A", "k1", []Permission{PermShare})))
	if err != nil {
		t.Fatal(err)
	}
	if len(u.VirtualFolders) != 0 || len(u.Permissions) != 1 {
		t.Fatalf("project with no protocol permissions exposed: %+v", u)
	}
}
