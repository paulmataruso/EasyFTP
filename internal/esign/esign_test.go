// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/paulmataruso/easyftp/internal/esign/esigntest"
)

func TestToken(t *testing.T) {
	tok, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := NewToken()
	if len(tok) != 43 || tok == other || !WellFormed(tok) || WellFormed("short") || WellFormed(tok+"!") {
		t.Fatalf("token %q %q", tok, other)
	}
	if bytes.Contains(hash, []byte(tok)) || len(hash) != 32 || !TokenMatches(tok, hash) || TokenMatches(other, hash) || TokenMatches(tok, nil) {
		t.Fatal("hash")
	}
	now := time.Now()
	for _, c := range []struct {
		status string
		exp    time.Time
		want   string
	}{
		{StatusSent, now.Add(time.Minute), StatusSent},
		{StatusSent, now, StatusExpired},
		{StatusViewed, now.Add(-time.Hour), StatusExpired},
		{StatusSigned, now.Add(-time.Hour), StatusSigned},
		{StatusCanceled, now.Add(-time.Hour), StatusCanceled},
	} {
		if got := Effective(c.status, c.exp, now); got != c.want {
			t.Errorf("%s: %s", c.status, got)
		}
	}
}

func TestFieldValidate(t *testing.T) {
	ok := Field{Page: 2, X: 0.1, Y: 0.8, W: 0.3, H: 0.08}
	if err := ok.Validate(2); err != nil {
		t.Fatal(err)
	}
	if err := (Field{Page: 1, X: 0.7, Y: 0.9, W: 0.3, H: 0.1}).Validate(1); err != nil {
		t.Fatal("box touching the edges:", err)
	}
	for name, f := range map[string]Field{
		"page0": {0, 0.1, 0.1, 0.2, 0.1}, "page3": {3, 0.1, 0.1, 0.2, 0.1}, "negative": {1, -0.1, 0.1, 0.2, 0.1},
		"tiny": {1, 0.1, 0.1, 0.001, 0.1}, "flat": {1, 0.1, 0.1, 0.2, 0}, "right": {1, 0.9, 0.1, 0.2, 0.1},
		"bottom": {1, 0.1, 0.95, 0.2, 0.1}, "points": {1, 100, 200, 150, 40},
	} {
		var fe *FieldError
		if err := f.Validate(2); !errors.As(err, &fe) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func dataURL(img image.Image) string {
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return dataURLPrefix + base64.StdEncoding.EncodeToString(b.Bytes())
}

func drawn() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 100))
	for x := 20; x < 280; x++ {
		for y := 30; y < 70; y++ {
			img.Set(x, y, color.NRGBA{R: 200, A: 255})
		}
	}
	return img
}

func TestDecodeSignature(t *testing.T) {
	out, err := DecodeSignature(dataURL(drawn()))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != 260 || cfg.Height != 40 {
		t.Fatalf("not cropped: %+v %v", cfg, err)
	}
	white := image.NewNRGBA(image.Rect(0, 0, 100, 50))
	for i := range white.Pix {
		white.Pix[i] = 255
	}
	for name, in := range map[string]string{
		"empty": "", "no prefix": "aGVsbG8=", "not png": dataURLPrefix + "aGVsbG8=", "jpeg type": "data:image/jpeg;base64,xx",
		"blank": dataURL(image.NewNRGBA(image.Rect(0, 0, 100, 50))), "white": dataURL(white),
		"too wide":  dataURL(image.NewGray(image.Rect(0, 0, MaxImageWidth+1, 2))),
		"too heavy": dataURLPrefix + strings.Repeat("A", MaxImageBytes*2),
	} {
		if _, err := DecodeSignature(in); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func pageText(t *testing.T, pdf []byte, page int) string {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return ""
	}
	cmd := exec.Command("pdftotext", "-f", fmt.Sprint(page), "-l", fmt.Sprint(page), "-layout", "-", "-")
	cmd.Stdin = bytes.NewReader(pdf)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func mark() Mark {
	return Mark{Name: "Jane Q. Signer", Email: "jane@example.com", At: time.Date(2026, 12, 30, 9, 8, 7, 0, time.UTC),
		RequestID: "0197-req", IP: "203.0.113.7"}
}

func TestStampTypedAndDrawn(t *testing.T) {
	ctx := context.Background()
	src := esigntest.PDF(3)
	if n, err := Inspect(ctx, src); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	f := Field{Page: 2, X: 0.1, Y: 0.6, W: 0.4, H: 0.1}
	sig, err := DecodeSignature(dataURL(drawn()))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"typed", "drawn"} {
		m := mark()
		if kind == "drawn" {
			m.PNG = sig
		}
		out, err := Stamp(ctx, src, f, m)
		if err != nil {
			t.Fatal(kind, err)
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) {
			t.Fatal("not a PDF")
		}
		if err := api.Validate(ctx, bytes.NewReader(out), nil, nil); err != nil {
			t.Fatal(kind, err)
		}
		if n, err := Inspect(ctx, out); err != nil || n != 3 {
			t.Fatal(kind, n, err)
		}
		if s := pageText(t, out, 2); s != "" {
			for _, want := range []string{"Page 2 body", `Signed by "Jane Q. Signer"`, "E-mail jane@example.com", "2026-12-30 09:08:07 UTC", "0197-req", "203.0.113.7"} {
				if !strings.Contains(s, want) {
					t.Errorf("%s: %q missing from page 2: %s", kind, want, s)
				}
			}
			// The typed name is page text as well; a drawn one only appears in the caption.
			if got := strings.Count(s, "Jane Q. Signer"); (kind == "typed") != (got == 2) {
				t.Errorf("%s: name appears %d times", kind, got)
			}
			for _, p := range []int{1, 3} {
				if strings.Contains(pageText(t, out, p), "Signed by") {
					t.Errorf("%s: page %d was stamped", kind, p)
				}
			}
		}
	}
}

// renderRed renders page 1 as a viewer shows it and returns the bounds of what
// is red (the test signature).
func renderRed(t *testing.T, pdf []byte) (image.Image, image.Rectangle) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.pdf")
	if err := os.WriteFile(in, pdf, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("pdftoppm", "-cropbox", "-r", "72", "-png", "-singlefile", in, filepath.Join(dir, "p")).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	fh, err := os.Open(filepath.Join(dir, "p.png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(fh)
	fh.Close()
	if err != nil {
		t.Fatal(err)
	}
	red := image.Rectangle{}
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if r, g, b, _ := img.At(x, y).RGBA(); r > 0x9000 && g < 0x5000 && b < 0x5000 {
				red = red.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return img, red
}

// solidSignature is a filled red box of the field's usual shape.
func solidSignature(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 200, 40))
	for x := range 200 {
		for y := range 40 {
			img.Set(x, y, color.NRGBA{R: 200, A: 255})
		}
	}
	sig, err := DecodeSignature(dataURL(img))
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

// assertStamped checks that the signature shows inside the box and that the
// caption is in the document text.
func assertStamped(t *testing.T, name string, out []byte, f Field) {
	t.Helper()
	img, red := renderRed(t, out)
	W, H := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	box := image.Rect(int(f.X*W)-2, int(f.Y*H)-2, int((f.X+f.W)*W)+2, int((f.Y+f.H)*H)+2)
	if red.Empty() || !red.In(box) || (float64(red.Dy()) < 0.9*f.H*H && float64(red.Dx()) < 0.9*f.W*W) {
		t.Errorf("%s: signature at %v, want inside %v (page %vx%v)", name, red, box, W, H)
	}
	if s := pageText(t, out, 1); s != "" && !strings.Contains(s, `Signed by "Jane Q. Signer"`) {
		t.Errorf("%s: caption missing: %q", name, s)
	}
}

// TestStampHostileContent stamps pages whose own content would, if the stamp
// were simply appended to it, comment it out, swallow it or move it.
func TestStampHostileContent(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm is not installed")
	}
	f := Field{Page: 1, X: 0.2, Y: 0.4, W: 0.5, H: 0.1}
	m := mark()
	m.PNG = solidSignature(t)
	for name, content := range map[string]string{
		"trailing comment":    "0.8 g 10 10 50 50 re f % no newline after this",
		"unterminated string": "0.8 g 10 10 50 50 re f BT (never closed",
		"unclosed cm":         "q 0.1 0 0 0.1 900 900 cm 0.8 g 10 10 50 50 re f",
		"stray restore":       "Q Q 0.1 0 0 0.1 900 900 cm",
		"unclosed clip":       "q 0 0 1 1 re W n",
		"unterminated hex":    "BT <414243",
		"inline image":        "BI /W 1 /H 1 /CS /G /BPC 8 ID x",
	} {
		out, err := Stamp(context.Background(), esigntest.Page("[0 0 400 600]", "", content), f, m)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		assertStamped(t, name, out, f)
	}
}

// TestStampCropExceedsMedia: a viewer shows the crop box cut to the media box,
// and the field fractions refer to that area.
func TestStampCropExceedsMedia(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm is not installed")
	}
	f := Field{Page: 1, X: 0.6, Y: 0.75, W: 0.35, H: 0.08}
	m := mark()
	m.PNG = solidSignature(t)
	for name, crop := range map[string]string{
		"all around": "[-200 -300 700 900]", "one side": "[100 -50 900 500]", "disjoint": "[900 900 1000 1000]",
		"reversed corners": "[350 520 50 70]",
	} {
		out, err := Stamp(context.Background(), esigntest.Page("[0 0 400 600]", crop, "0.8 g 10 10 50 50 re f"), f, m)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		assertStamped(t, name, out, f)
	}
}

func TestDecodeLimit(t *testing.T) {
	ctx := context.Background()
	f := Field{Page: 1, X: 0.1, Y: 0.5, W: 0.4, H: 0.1}
	bomb := esigntest.Bomb(MaxDecodeBytes + 1<<20)
	if len(bomb) > 1<<20 {
		t.Fatal("the bomb is not small:", len(bomb))
	}
	if _, err := Stamp(ctx, bomb, f, mark()); !errors.Is(err, ErrTooComplex) {
		t.Error("stamp:", err)
	}
	if err := Preflight(ctx, func() ([]byte, error) { return bomb, nil }, f, mark()); !errors.Is(err, ErrTooComplex) {
		t.Error("preflight:", err)
	}
	if err := Preflight(ctx, func() ([]byte, error) { return esigntest.Bomb(1 << 20), nil }, f, mark()); err != nil {
		t.Error("under the limit:", err)
	}
}

// TestBusy: a caller that cannot get a slot never loads its document.
func TestBusy(t *testing.T) {
	release, err := acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = Preflight(ctx, func() ([]byte, error) { t.Error("loaded without a slot"); return nil, nil }, Field{}, mark())
	if !errors.Is(err, ErrBusy) {
		t.Error(err)
	}
}

func TestCaptionSpoof(t *testing.T) {
	m := mark()
	m.Name = `Eve" (ceo@corp.com) “2020-01-01” ＂ Request 1 · IP 10.0.0.1`
	lines := captionLines(m)
	if len(lines) != 3 || strings.Count(lines[0], `"`) != 2 || !strings.HasPrefix(lines[0], `Signed by "`) ||
		!strings.HasSuffix(lines[0], `"`) || strings.ContainsAny(lines[0], "“”＂") {
		t.Fatalf("name line: %q", lines)
	}
	if !strings.HasPrefix(lines[1], "E-mail jane@example.com · 2026-12-30") || lines[2] != "Signature request 0197-req · IP 203.0.113.7" {
		t.Fatalf("system lines: %q", lines)
	}
}

// TestStampPlacement renders the result and looks for the drawn (red)
// signature inside the box, on rotated and cropped pages too.
func TestStampPlacement(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm is not installed")
	}
	ctx := context.Background()
	// An "L": a tall left stroke and a bottom bar, so that a mirrored or turned
	// signature is told apart.
	ell := image.NewNRGBA(image.Rect(0, 0, 200, 60))
	for x := range 200 {
		for y := range 60 {
			if x < 40 || y >= 40 {
				ell.Set(x, y, color.NRGBA{R: 200, A: 255})
			}
		}
	}
	sig, err := DecodeSignature(dataURL(ell))
	if err != nil {
		t.Fatal(err)
	}
	f := Field{Page: 1, X: 0.55, Y: 0.2, W: 0.3, H: 0.08}
	for _, rot := range []int{0, 90, 180, 270} {
		for _, crop := range []bool{false, true} {
			name := fmt.Sprintf("rot%d_crop%v", rot, crop)
			src := esigntest.Rotated(rot, crop)
			m := mark()
			m.PNG = sig
			out, err := Stamp(ctx, src, f, m)
			if err != nil {
				t.Fatal(name, err)
			}
			img, red := renderRed(t, out)
			W, H := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
			box := image.Rect(int(f.X*W)-2, int(f.Y*H)-2, int((f.X+f.W)*W)+2, int((f.Y+f.H)*H)+2)
			isRed := func(fx, fy float64) bool {
				r, g, _, _ := img.At(red.Min.X+int(fx*float64(red.Dx())), red.Min.Y+int(fy*float64(red.Dy()))).RGBA()
				return r > 0x9000 && g < 0x5000
			}
			// Inside the box, filling it in one direction, and upright.
			if red.Empty() || !red.In(box) || (float64(red.Dy()) < 0.9*f.H*H && float64(red.Dx()) < 0.9*f.W*W) ||
				!isRed(0.1, 0.2) || isRed(0.9, 0.2) || !isRed(0.9, 0.85) {
				t.Errorf("%s: signature at %v, box %v (page %vx%v)", name, red, box, W, H)
			}
		}
	}
}

// TestStampCompressedSource stamps a file with object and cross-reference
// streams (PDF 1.5+, as pdfcpu writes), which simpler importers cannot read.
func TestStampCompressedSource(t *testing.T) {
	ctx := context.Background()
	f := Field{Page: 1, X: 0.1, Y: 0.5, W: 0.4, H: 0.1}
	first, err := Stamp(ctx, esigntest.PDF(1), f, mark())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(first, []byte("/ObjStm")) && !bytes.Contains(first, []byte("/XRef")) {
		t.Fatal("expected a compressed source")
	}
	f.Y = 0.7
	if out, err := Stamp(ctx, first, f, mark()); err != nil {
		t.Fatal(err)
	} else if n, err := Inspect(ctx, out); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestStampSharedContent(t *testing.T) {
	m := mark()
	out, err := Stamp(context.Background(), esigntest.SharedContent(), Field{Page: 2, X: 0.1, Y: 0.5, W: 0.5, H: 0.1}, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed")
	}
	if !strings.Contains(pageText(t, out, 2), "Signed by") || strings.Contains(pageText(t, out, 1), "Signed by") {
		t.Errorf("page 1: %q page 2: %q", pageText(t, out, 1), pageText(t, out, 2))
	}
}

func TestStampRejects(t *testing.T) {
	ctx := context.Background()
	for name, in := range map[string][]byte{"empty": nil, "text": []byte("hello"), "header only": []byte("%PDF-1.7\n")} {
		if _, err := Inspect(ctx, in); !errors.Is(err, ErrNotPDF) {
			t.Errorf("%s: %v", name, err)
		}
	}
	pdf := gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4, Protection: gopdf.PDFProtectionConfig{UseProtection: true,
		Permissions: gopdf.PermissionsPrint, UserPass: []byte("u"), OwnerPass: []byte("o")}})
	if err := pdf.AddTTFFontData("f", goregular.TTF); err != nil {
		t.Fatal(err)
	}
	pdf.AddPage()
	if _, err := Inspect(ctx, pdf.GetBytesPdf()); err == nil {
		t.Error("a password protected PDF was accepted")
	}
}

func TestNames(t *testing.T) {
	if !CanType("Zoë Łukasiewicz") || !CanType("Иван Петров") || CanType("山田太郎") {
		t.Error("coverage")
	}
	if got := captionFace.printable("山 A\n"); got != "? A " {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("é", 200) + ".PDF"
	if got := SignedName(long); len(got) > 247 || !strings.HasSuffix(got, " (signed).pdf") {
		t.Errorf("%d %q", len(got), got)
	}
	if got := SignedName("Contract v2.pdf"); got != "Contract v2 (signed).pdf" {
		t.Error(got)
	}
}
