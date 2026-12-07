// SPDX-License-Identifier: AGPL-3.0-only

package audit

import (
	"math"
	"strings"
	"testing"
)

func TestRFC8785Vectors(t *testing.T) {
	// RFC 8785 section 3.2.2
	in := `{"numbers":[333333333.33333329,1E30,4.50,2e-3,0.000000000000000000000000001],"string":"\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/","literals":[null,true,false]}`
	want := `{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],"string":"€$\u000f\nA'B\"\\\\\"/"}`
	got, err := CanonicalizeGeneral([]byte(in))
	if err != nil || string(got) != want {
		t.Fatalf("got %s err %v\nwant %s", got, err, want)
	}
	// RFC 8785 section 3.2.3: UTF-16 code unit ordering
	in = `{"\u20ac":"Euro Sign","\r":"Carriage Return","\ufb33":"Hebrew Letter Dalet With Dagesh","1":"One","\ud83d\ude00":"Emoji: Grinning Face","\u0080":"Control","\u00f6":"Latin Small Letter O With Diaeresis"}`
	want = "{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\",\"ö\":\"Latin Small Letter O With Diaeresis\",\"€\":\"Euro Sign\",\"😀\":\"Emoji: Grinning Face\",\"\ufb33\":\"Hebrew Letter Dalet With Dagesh\"}"
	got, err = CanonicalizeGeneral([]byte(in))
	if err != nil || string(got) != want {
		t.Fatalf("got %q err %v\nwant %q", got, err, want)
	}
	// strict mode accepts the same sort test (no numbers beyond ints)
	if g2, err := Canonicalize([]byte(in)); err != nil || string(g2) != want {
		t.Fatalf("strict: %v", err)
	}
}

func TestES6Numbers(t *testing.T) {
	// RFC 8785 appendix B
	cases := []struct {
		bits uint64
		want string
	}{
		{0x0000000000000000, "0"}, {0x8000000000000000, "0"},
		{0x0000000000000001, "5e-324"}, {0x8000000000000001, "-5e-324"},
		{0x7fefffffffffffff, "1.7976931348623157e+308"}, {0xffefffffffffffff, "-1.7976931348623157e+308"},
		{0x4340000000000000, "9007199254740992"}, {0xc340000000000000, "-9007199254740992"},
		{0x4430000000000000, "295147905179352830000"},
		{0x44b52d02c7e14af5, "9.999999999999997e+22"}, {0x44b52d02c7e14af6, "1e+23"}, {0x44b52d02c7e14af7, "1.0000000000000001e+23"},
		{0x444b1ae4d6e2ef4e, "999999999999999700000"}, {0x444b1ae4d6e2ef4f, "999999999999999900000"}, {0x444b1ae4d6e2ef50, "1e+21"},
		{0x3eb0c6f7a0b5ed8c, "9.999999999999997e-7"}, {0x3eb0c6f7a0b5ed8d, "0.000001"},
	}
	for _, c := range cases {
		if got := FormatES6Number(math.Float64frombits(c.bits)); got != c.want {
			t.Errorf("%#x: got %s want %s", c.bits, got, c.want)
		}
	}
	for _, bad := range []string{"NaN", "Infinity", "1e999", "-1e999"} {
		if _, err := CanonicalizeGeneral([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestStrictRejects(t *testing.T) {
	bad := []string{
		`1.5`, `1.0`, `1e3`, `1E3`, `-0`, `9007199254740992`, `-9007199254740992`, `[0.1]`, `{"a":2.5}`,
		`{"a":1,"a":2}`, `"\u0000"`, "\"a\x00b\"", `"\ud800"`, `"\udc00x"`, `"\ud800\u0041"`,
		`{`, `[1,]`, `{"a":}`, `01`, `+1`, `.5`, `1.`, `tru`, `nul`, `"abc`, "\"\n\"", `'x'`, `[1] x`, `""""`,
		"\"\xff\"", `"\x41"`,
	}
	for _, b := range bad {
		if _, err := Canonicalize([]byte(b)); err == nil {
			t.Errorf("strict accepted %q", b)
		}
	}
	deep := strings.Repeat("[", 200) + strings.Repeat("]", 200)
	if _, err := Canonicalize([]byte(deep)); err == nil {
		t.Error("deep nesting accepted")
	}
	if _, err := CanonicalizeGeneral([]byte(`{"a":1,"a":2}`)); err == nil {
		t.Error("general accepted duplicate keys")
	}
}

func TestStrictAccepts(t *testing.T) {
	cases := map[string]string{
		` { "b" : [ 1 , 2 ] , "a" : null } `: `{"a":null,"b":[1,2]}`,
		`9007199254740991`:                   `9007199254740991`,
		`-9007199254740991`:                  `-9007199254740991`,
		`"\u00e9\ud83d\ude00\u007f"`:         "\"é😀\x7f\"",
		`"\u2028"`:                           "\"\u2028\"",
		`"\u001f\b\f\t"`:                     `"\u001f\b\f\t"`,
		`[]`:                                 `[]`, `{}`: `{}`, `0`: `0`,
	}
	for in, want := range cases {
		got, err := Canonicalize([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("%q: got %q err %v want %q", in, got, err, want)
		}
	}
}

func FuzzCanonicalize(f *testing.F) {
	for _, s := range []string{`{"b":1,"a":[true,null,"x"]}`, `"\u20ac"`, `[1,2,3]`, `{"\ud83d\ude00":0,"\ufb33":1}`, `{"a":{"b":{}}}`, `1.5`, ``} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		for _, canon := range []func([]byte) ([]byte, error){Canonicalize, CanonicalizeGeneral} {
			out, err := canon(in)
			if err != nil {
				continue
			}
			// idempotent: canonical form canonicalises to itself
			again, err := canon(out)
			if err != nil || string(again) != string(out) {
				t.Fatalf("not idempotent: %q -> %q -> %q (%v)", in, out, again, err)
			}
		}
		if out, err := Canonicalize(in); err == nil {
			// strict output is also valid general output and identical
			g, err := CanonicalizeGeneral(out)
			if err != nil || string(g) != string(out) {
				t.Fatalf("strict output rejected by general mode: %q", out)
			}
			// no whitespace outside strings is a consequence of the format; check compactness cheaply
			if strings.ContainsAny(string(out), "\n\r\t") {
				t.Fatalf("raw control char in canonical output: %q", out)
			}
		}
	})
}
