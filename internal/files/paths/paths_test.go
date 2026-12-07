// SPDX-License-Identifier: AGPL-3.0-only

package paths

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateNameTable(t *testing.T) {
	bads := map[string]string{
		"":                       RuleEmpty,
		".":                      RuleDot,
		"..":                     RuleDot,
		" .. ":                   RuleDot,
		"a/b":                    RuleSeparator,
		`a\b`:                    RuleSeparator,
		"a\x00b":                 RuleNUL,
		"a\x01b":                 RuleControl,
		"a\x7fb":                 RuleControl,
		"a\u0085b":               RuleControl,
		"a‮b":                    RuleBidi,
		"a⁧b":                    RuleBidi,
		"name.":                  RuleTrailing,
		"name ":                  RuleTrailing,
		" name":                  RuleLeadingSpace,
		"con":                    RuleReserved,
		"CON.txt":                RuleReserved,
		"Aux.tar.gz":             RuleReserved,
		"nul":                    RuleReserved,
		"com1":                   RuleReserved,
		"LPT9.log":               RuleReserved,
		"a<b":                    RuleHostile,
		"a:b":                    RuleHostile,
		`a"b`:                    RuleHostile,
		"a|b":                    RuleHostile,
		"a?b":                    RuleHostile,
		"a*b":                    RuleHostile,
		"\xff\xfe":               RuleUTF8,
		strings.Repeat("x", 256): RuleTooLong,
	}
	for in, rule := range bads {
		_, err := ValidateName(in)
		var ne *NameError
		if !errors.As(err, &ne) || ne.Rule != rule || !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateName(%q) = %v, want rule %s", in, err, rule)
		}
	}
	// Lookalikes and encoded forms are ordinary names: they are not separators or dots on Linux.
	goods := []string{"%2e%2e", "%2e%2e%2f", "..%2f", "．．", "․․", "／etc", "com10", "console", "report.pdf", "..hidden", "a b", "é", strings.Repeat("x", 255)}
	for _, g := range goods {
		if _, err := ValidateName(g); err != nil {
			t.Errorf("ValidateName(%q) rejected: %v", g, err)
		}
	}
}

func TestCleanAttacks(t *testing.T) {
	bads := []string{"", "/a/../b", "..", "/..", "/a/./b", "a//b", "/a/b/../../..", "/a\x00", `/a\..\b`, "/a/%00", "/a/‮", "/a/CON", "/a/b.", strings.Repeat("/a", 65), "/" + strings.Repeat(strings.Repeat("x", 200)+"/", 21)}
	for _, b := range bads {
		p, err := Clean(b)
		if b == "/a/%00" { // literal percent text is a valid name
			if err != nil {
				t.Errorf("Clean(%q): %v", b, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("Clean(%q) = %q, want error", b, p)
		}
	}
	for in, want := range map[string]string{"/": "/", "a": "/a", "/a/b/": "/a/b", "/A/B.txt": "/A/B.txt"} {
		got, err := Clean(in)
		if err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// Lookalike dots never become traversal: NFC does not fold them.
	if got, err := Clean("/．．/x"); err != nil || strings.Contains(got, "/../") || got != "/．．/x" {
		t.Errorf("fullwidth dots: %q %v", got, err)
	}
}

func TestNFCEquivalence(t *testing.T) {
	nfc, nfd := "café.txt", "café.txt"
	a, err := ValidateName(nfd)
	if err != nil || a != nfc {
		t.Fatalf("NFD not normalised: %q %v", a, err)
	}
	p1, _ := Clean("/Dür/" + nfc)
	p2, _ := Clean("/Dür/" + nfd)
	if p1 != p2 {
		t.Fatalf("paths differ: %q %q", p1, p2)
	}
	if FoldKey(nfc) != FoldKey(nfd) || FoldKey("Report.PDF") != FoldKey("report.pdf") || FoldKey("STRASSE") != FoldKey("straße") {
		t.Fatal("fold keys differ")
	}
}

func TestSplitJoinKeepBoth(t *testing.T) {
	if p, n := Split("/a/b/c.txt"); p != "/a/b" || n != "c.txt" {
		t.Fatal(p, n)
	}
	if p, n := Split("/a"); p != "/" || n != "a" {
		t.Fatal(p, n)
	}
	if Join("/", "a") != "/a" || Join("/a", "b") != "/a/b" {
		t.Fatal("join")
	}
	if KeepBothName("a.tar.gz", 1) != "a.tar (1).gz" || KeepBothName(".env", 2) != ".env (2)" || RestoredName("x.pdf", 0) != "x (restored).pdf" || RestoredName("x.pdf", 2) != "x (restored 2).pdf" {
		t.Fatal(KeepBothName("a.tar.gz", 1), RestoredName("x.pdf", 2))
	}
	long := strings.Repeat("é", 120) + ".txt"
	if n := KeepBothName(long, 10); len(n) > MaxNameBytes {
		t.Fatal(len(n))
	}
	if !IsWithin("/a/b", "/a") || IsWithin("/ab", "/a") || !IsWithin("/x", "/") {
		t.Fatal("within")
	}
}

func TestNameIssues(t *testing.T) {
	for in, want := range map[string]string{"ok.txt": "", "con.txt": RuleReserved, "a:b": RuleHostile, "x.": RuleTrailing, "café": RuleUnnormalised, "a‮b": "unsafe"} {
		if got := NameIssues(in); got != want {
			t.Errorf("NameIssues(%q) = %q want %q", in, got, want)
		}
	}
}
