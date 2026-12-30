// SPDX-License-Identifier: AGPL-3.0-only

package office

import (
	"path"
	"slices"
	"strings"
)

// Document types of the editor.
const (
	TypeWord  = "word"
	TypeCell  = "cell"
	TypeSlide = "slide"
)

// Format describes a file extension the Document Server opens.
type Format struct {
	Ext          string // lower case, without the dot
	DocumentType string // word, cell or slide
	Editable     bool   // false: opens view only
}

var formats = map[string]Format{}

var images = []string{"png", "jpg", "jpeg", "gif", "bmp", "tif", "tiff", "webp"}

// targets are the conversion outputs per document type.
var targets = map[string][]string{
	TypeWord:  {"pdf", "docx", "odt", "rtf", "txt"},
	TypeCell:  {"pdf", "xlsx", "ods", "csv"},
	TypeSlide: {"pdf", "pptx", "odp"},
}

func init() {
	add := func(docType string, editable bool, exts ...string) {
		for _, e := range exts {
			formats[e] = Format{Ext: e, DocumentType: docType, Editable: editable}
		}
	}
	add(TypeWord, true, "docx", "doc", "odt", "rtf", "txt")
	add(TypeCell, true, "xlsx", "xls", "ods", "csv")
	add(TypeSlide, true, "pptx", "ppt", "odp")
	add(TypeWord, false, "docm", "dot", "dotm", "dotx", "ott", "fodt")
	add(TypeCell, false, "xlsm", "xlsb", "xlt", "xltm", "xltx", "ots", "fods")
	add(TypeSlide, false, "pptm", "pps", "ppsm", "ppsx", "pot", "potm", "potx", "otp", "fodp")
}

// Ext is the lower-case extension of a file name, without the dot.
func Ext(name string) string { return strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")) }

// Classify reports how the editor handles a file name.
func Classify(name string) (Format, bool) {
	f, ok := formats[Ext(name)]
	return f, ok
}

// IsImage reports whether the name is an image the app converts to PDF itself.
func IsImage(name string) bool { return slices.Contains(images, Ext(name)) }

// Targets lists what a file can be converted to (nil: nothing).
func Targets(name string) []string {
	if IsImage(name) {
		return []string{"pdf"}
	}
	f, ok := Classify(name)
	if !ok {
		return nil
	}
	var out []string
	for _, t := range targets[f.DocumentType] {
		if t != f.Ext {
			out = append(out, t)
		}
	}
	return out
}

// convertibleBack reports whether the Document Server can write ext from the
// format it saved in (it cannot write the legacy binary doc, xls and ppt).
func convertibleBack(saved, ext string) bool {
	f, ok := formats[saved]
	return ok && slices.Contains(targets[f.DocumentType], ext)
}
