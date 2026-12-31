// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/filter"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
	"github.com/signintech/gopdf"
)

// MaxSourceBytes bounds the PDFs that can be sent for signing (they are
// processed in memory).
const MaxSourceBytes = 40 << 20

// MaxDecodeBytes bounds every decompressed stream and the combined content of a
// page: a small file can otherwise inflate to gigabytes.
const MaxDecodeBytes = 48 << 20

var (
	// ErrNotPDF marks input that is not a readable PDF.
	ErrNotPDF = errors.New("esign: not a readable PDF")
	// ErrEncrypted marks a password protected or restricted PDF.
	ErrEncrypted = errors.New("esign: the PDF is encrypted")
	// ErrTooLarge marks a PDF over MaxSourceBytes.
	ErrTooLarge = errors.New("esign: the PDF is too large to sign")
	// ErrTooComplex marks a PDF that decompresses to more than MaxDecodeBytes.
	ErrTooComplex = errors.New("esign: the PDF is too complex to sign")
	// ErrBusy means no processing slot came free in time.
	ErrBusy = errors.New("esign: busy")
)

func init() {
	// pdfcpu must not read or write a configuration directory in the home
	// folder. This is what the deprecated api.DisableConfigDir did; setting the
	// path to "disable" is the current, non-deprecated way.
	model.ConfigPath = "disable"
}

// slots bounds concurrent PDF processing, which is memory hungry. Take the slot
// BEFORE loading a document, so that waiting callers hold no copy of one.
var slots = make(chan struct{}, 1)

func acquire(ctx context.Context) (func(), error) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrBusy, ctx.Err())
	}
}

// pdfErr classifies a pdfcpu failure.
func pdfErr(what string, err error) error {
	if errors.Is(err, filter.ErrDecodeLimitExceeded) {
		return fmt.Errorf("%w: %s: %v", ErrTooComplex, what, err)
	}
	return fmt.Errorf("%w: %s: %v", ErrNotPDF, what, err)
}

func read(ctx context.Context, data []byte) (*model.Context, error) {
	if len(data) > MaxSourceBytes {
		return nil, ErrTooLarge
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, ErrNotPDF
	}
	conf := model.NewDefaultConfiguration()
	conf.Limits.MaxDecodeBytes = MaxDecodeBytes
	pc, err := api.ReadAndValidate(ctx, bytes.NewReader(data), conf)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, pdfErr("read", err)
	}
	if pc.Encrypt != nil {
		return nil, ErrEncrypted
	}
	if err := pc.EnsurePageCount(); err != nil || pc.PageCount < 1 {
		return nil, ErrNotPDF
	}
	return pc, nil
}

// guard turns a panic on hostile input into ErrNotPDF.
func guard(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%w: %v", ErrNotPDF, r)
	}
}

// Inspect checks that data can be signed and returns its page count.
func Inspect(ctx context.Context, data []byte) (pages int, err error) {
	release, err := acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	defer guard(&err)
	pc, err := read(ctx, data)
	if err != nil {
		return 0, err
	}
	return pc.PageCount, nil
}

// Mark is what gets printed: the signature and who made it.
type Mark struct {
	Name, Email string
	// PNG is the drawn signature (from DecodeSignature); nil types the name.
	PNG       []byte
	At        time.Time
	RequestID string
	IP        string
}

// Stamp returns src with the signature drawn in the field box of its page, a
// "Signed by" caption and an audit line next to it. Everything else in the
// document (text, forms, annotations) is kept.
func Stamp(ctx context.Context, src []byte, f Field, m Mark) (out []byte, err error) {
	release, err := acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return stamp(ctx, src, f, m)
}

// Preflight runs the whole of Stamp on the document load returns and discards
// the result, so that a document that cannot be signed is refused to its sender
// and not to the signer. load runs inside the processing slot.
func Preflight(ctx context.Context, load func() ([]byte, error), f Field, m Mark) error {
	release, err := acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	data, err := load()
	if err != nil {
		return err
	}
	_, err = stamp(ctx, data, f, m)
	return err
}

// stamp is Stamp for callers that hold a slot.
func stamp(ctx context.Context, src []byte, f Field, m Mark) (out []byte, err error) {
	defer guard(&err)
	pc, err := read(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := f.Validate(pc.PageCount); err != nil {
		return nil, err
	}
	d, _, attrs, err := pc.PageDict(ctx, f.Page, false)
	if err != nil || d == nil || attrs == nil {
		return nil, ErrNotPDF
	}
	media, box := pageBoxes(attrs.MediaBox, attrs.CropBox)
	if media == nil {
		return nil, ErrNotPDF
	}
	rot := ((attrs.Rotate % 360) + 360) % 360
	if rot%90 != 0 {
		rot = 0
	}
	// The page as displayed.
	w, h := box.Width(), box.Height()
	if rot == 90 || rot == 270 {
		w, h = h, w
	}
	overlay, err := drawOverlay(w, h, f, m)
	if err != nil {
		return nil, err
	}
	// The overlay is drawn upright in display space and turned by the page's
	// rotation into page space. pdfcpu would flatten a rotated page on its own
	// (and turn the content), so it sees the page unrotated and /Rotate is put
	// back afterwards.
	wm, err := api.PDFWatermarkForReadSeeker(ctx, bytes.NewReader(overlay), 1,
		fmt.Sprintf("scalefactor:1 abs, rotation:%d, position:c, opacity:1", signedAngle(rot)), true, false, types.POINTS)
	if err != nil {
		return nil, fmt.Errorf("esign: overlay: %w", err)
	}
	if err := isolateContents(pc, d, attrs.Resources, media, f.Page); err != nil {
		return nil, pdfErr("contents", err)
	}
	d["Rotate"] = types.Integer(0)
	d["CropBox"] = box.Array()
	d["MediaBox"] = media.Array()
	if err := pdfcpu.AddWatermarks(ctx, pc, types.IntSet{f.Page: true}, wm); err != nil {
		return nil, pdfErr("stamp", err)
	}
	d, _, _, err = pc.PageDict(ctx, f.Page, false)
	if err != nil || d == nil {
		return nil, ErrNotPDF
	}
	d["Rotate"] = types.Integer(rot)
	var buf bytes.Buffer
	if err := api.WriteContext(ctx, pc, &buf); err != nil {
		return nil, fmt.Errorf("esign: write: %w", err)
	}
	return buf.Bytes(), nil
}

// pageBoxes returns the page's media box and the area a viewer displays: the
// crop box cut to the media box (pdf.js falls back to the media box when they
// do not overlap). Both are nil when the page has no usable size.
func pageBoxes(mediaBox, cropBox *types.Rectangle) (media, visible *types.Rectangle) {
	if mediaBox == nil {
		return nil, nil
	}
	norm := func(r *types.Rectangle) (x0, y0, x1, y1 float64) {
		return math.Min(r.LL.X, r.UR.X), math.Min(r.LL.Y, r.UR.Y), math.Max(r.LL.X, r.UR.X), math.Max(r.LL.Y, r.UR.Y)
	}
	mx0, my0, mx1, my1 := norm(mediaBox)
	if !(mx1 > mx0 && my1 > my0) {
		return nil, nil
	}
	media = types.NewRectangle(mx0, my0, mx1, my1)
	if cropBox != nil {
		x0, y0, x1, y1 := norm(cropBox)
		x0, y0, x1, y1 = math.Max(x0, mx0), math.Max(y0, my0), math.Min(x1, mx1), math.Min(y1, my1)
		if x1 > x0 && y1 > y0 {
			return media, types.NewRectangle(x0, y0, x1, y1)
		}
	}
	return media, types.NewRectangle(mx0, my0, mx1, my1)
}

// origName is the resource name of the original page inside the stamped one.
const origName = "EfOrig"

// isolateContents moves the page's content, with its resources, into a form
// XObject and leaves the page with nothing but a call to it. A form has its own
// content stream and graphics state, so a trailing comment, an open string or a
// stray "q ... cm" in the original cannot hide or move what is stamped after it.
// It also gives the page a private copy: pdfcpu stamps by patching content
// streams in place, and pages may share them.
func isolateContents(pc *model.Context, d, inherited types.Dict, media *types.Rectangle, page int) error {
	content, err := pc.XRefTable.PageContent(d, page)
	if errors.Is(err, model.ErrNoContent) {
		delete(d, "Contents")
		return nil
	}
	if err != nil {
		return err
	}
	var res types.Object = types.Dict{}
	if own, ok := d.Find("Resources"); ok && own != nil {
		res = own
	} else if inherited != nil {
		res = inherited
	}
	add := func(content []byte, entries types.Dict) (*types.IndirectRef, error) {
		sd, err := pc.NewStreamDictForBuf(content)
		if err != nil {
			return nil, err
		}
		for k, v := range entries {
			sd.Dict[k] = v
		}
		if err := sd.Encode(); err != nil {
			return nil, err
		}
		return pc.IndRefForNewObject(*sd)
	}
	form, err := add(content, types.Dict{"Type": types.Name("XObject"), "Subtype": types.Name("Form"),
		"BBox": media.Array(), "Resources": res})
	if err != nil {
		return err
	}
	call, err := add([]byte("q /"+origName+" Do Q\n"), nil)
	if err != nil {
		return err
	}
	d["Contents"] = *call
	d["Resources"] = types.Dict{"XObject": types.Dict{origName: *form}}
	return nil
}

// signedAngle maps 270 to -90: pdfcpu takes angles from -180 to 180.
func signedAngle(deg int) int {
	if deg > 180 {
		return deg - 360
	}
	return deg
}

const (
	margin      = 4.0
	captionSize = 7.0
	minTextSize = 3.0
)

// captionLines are the lines printed next to the signature. The name is the
// only part the signer chooses: it stands alone on its line, in quotes, and
// cannot contain a quote, so it cannot pass for the system's fields below it.
func captionLines(m Mark) []string {
	ip := m.IP
	if ip == "" {
		ip = "unknown"
	}
	name := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Quotation_Mark, r) || r == '\u02ba' || r == '\u2033' || r == '\u2036' {
			return '\''
		}
		return r
	}, m.Name)
	return []string{
		captionFace.printable(`Signed by "` + name + `"`),
		captionFace.printable(fmt.Sprintf("E-mail %s · %s", m.Email, m.At.UTC().Format("2006-01-02 15:04:05 UTC"))),
		captionFace.printable(fmt.Sprintf("Signature request %s · IP %s", m.RequestID, ip)),
	}
}

// drawOverlay makes a transparent one-page PDF of the size of the page.
func drawOverlay(w, h float64, f Field, m Mark) ([]byte, error) {
	pdf := &gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: gopdf.Rect{W: w, H: h}})
	pdf.AddPage()
	for _, fc := range []*face{scriptFace, italicFace, captionFace} {
		if err := pdf.AddTTFFontData(fc.name, fc.data); err != nil {
			return nil, err
		}
	}
	bx, by, bw, bh := f.X*w, f.Y*h, f.W*w, f.H*h

	// text prints s with its baseline at (x, y), at most maxW wide.
	fit := func(fc *face, s string, size, maxW float64) (float64, float64, error) {
		if err := pdf.SetFont(fc.name, "", size); err != nil {
			return 0, 0, err
		}
		tw, err := pdf.MeasureTextWidth(s)
		if err != nil {
			return 0, 0, err
		}
		if tw > maxW && tw > 0 {
			size = math.Max(minTextSize, size*maxW/tw)
			if err := pdf.SetFont(fc.name, "", size); err != nil {
				return 0, 0, err
			}
			if tw, err = pdf.MeasureTextWidth(s); err != nil {
				return 0, 0, err
			}
		}
		return size, tw, nil
	}
	text := func(x, y float64, s string) error {
		pdf.SetXY(x, y)
		return pdf.Text(s)
	}

	if m.PNG != nil {
		cfg, err := png.DecodeConfig(bytes.NewReader(m.PNG))
		if err != nil {
			return nil, ErrImage
		}
		k := math.Min(bw/float64(cfg.Width), bh/float64(cfg.Height))
		iw, ih := float64(cfg.Width)*k, float64(cfg.Height)*k
		holder, err := gopdf.ImageHolderByBytes(m.PNG)
		if err != nil {
			return nil, ErrImage
		}
		if err := pdf.ImageByHolder(holder, bx+(bw-iw)/2, by+bh-ih, &gopdf.Rect{W: iw, H: ih}); err != nil {
			return nil, ErrImage
		}
	} else {
		fc := typedFace(m.Name)
		if fc == nil {
			return nil, errors.New("esign: the name cannot be typed")
		}
		pdf.SetTextColor(16, 32, 96)
		size, tw, err := fit(fc, m.Name, bh/1.15, bw*0.96)
		if err != nil {
			return nil, err
		}
		if err := text(bx+(bw-tw)/2, by+(bh-size*1.15)/2+size*0.85, m.Name); err != nil {
			return nil, err
		}
	}

	// The caption goes under the box, over it when there is no room below, and
	// inside its bottom edge as the last resort.
	const lineH = captionSize + 2
	lines := captionLines(m)
	blockH := lineH * float64(len(lines))
	top := by + bh + 1
	if top+blockH > h-1 {
		if top = by - blockH - 1; top < 1 {
			top = h - blockH - 1
		}
	}
	pdf.SetTextColor(60, 60, 60)
	for i, l := range lines {
		_, tw, err := fit(captionFace, l, captionSize, w-2*margin)
		if err != nil {
			return nil, err
		}
		x := math.Max(margin, math.Min(bx, w-margin-tw))
		if err := text(x, top+lineH*float64(i)+captionSize, l); err != nil {
			return nil, err
		}
	}
	return pdf.GetBytesPdfReturnErr()
}
