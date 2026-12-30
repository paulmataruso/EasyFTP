// SPDX-License-Identifier: AGPL-3.0-only

// Package esigntest builds small PDFs for tests.
package esigntest

import (
	"bytes"
	"compress/zlib"
	"fmt"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/goregular"
)

// PDF is an A4 document of pages pages reading "Page N body".
func PDF(pages int) []byte {
	pdf := gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4})
	if err := pdf.AddTTFFontData("f", goregular.TTF); err != nil {
		panic(err)
	}
	for i := 1; i <= pages; i++ {
		pdf.AddPage()
		if err := pdf.SetFont("f", "", 12); err != nil {
			panic(err)
		}
		pdf.SetXY(40, 40)
		if err := pdf.Cell(nil, fmt.Sprintf("Page %d body", i)); err != nil {
			panic(err)
		}
	}
	return pdf.GetBytesPdf()
}

// Rotated is a one-page 400x600 document with a /Rotate entry and optionally an
// off-center crop box. Its content leaves a transformation in effect, as
// sloppy generators do.
func Rotated(rotate int, crop bool) []byte {
	cropBox := ""
	if crop {
		cropBox = "/CropBox [50 70 350 520] "
	}
	content := "0.5 0 0 0.5 30 30 cm 0.8 g 10 10 100 100 re f"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 600] %s/Rotate %d /Resources << >> /Contents 4 0 R >>", cropBox, rotate),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
	}
	return build(objs)
}

// Page is a one-page document with the given page boxes (cropBox may be empty)
// and content.
func Page(mediaBox, cropBox, content string) []byte {
	if cropBox != "" {
		cropBox = "/CropBox " + cropBox + " "
	}
	return build([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox %s %s/Resources << >> /Contents 4 0 R >>", mediaBox, cropBox),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)})
}

// Bomb is a small one-page document whose content inflates to size bytes.
func Bomb(size int) []byte {
	var z bytes.Buffer
	w, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
	chunk := bytes.Repeat([]byte(" "), 1<<20)
	for left := size; left > 0; left -= len(chunk) {
		if _, err := w.Write(chunk[:min(left, len(chunk))]); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return build([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 600] /Resources << >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", z.Len(), z.String())})
}

// SharedContent is a two-page document whose pages use one content stream and
// one resource dictionary, as duplicated template pages often do.
func SharedContent() []byte {
	content := "0.8 g 10 10 100 100 re f"
	page := "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 600] /Resources 5 0 R /Contents 4 0 R >>"
	return build([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 2 >>", page,
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content), "<< >>", page})
}

// build assembles a file from the bodies of objects 1..n (object 1 is the root).
func build(objs []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}
