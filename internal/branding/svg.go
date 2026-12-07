// SPDX-License-Identifier: AGPL-3.0-only

// Package branding is the logo pipeline (SVG sanitiser, raster re-encoder with
// margin trimming) and the white-label colour token derivation.
package branding

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Errors returned by the pipeline. ErrRejected means the file is unsafe or
// malformed (400); ErrTooLarge means a size or dimension limit (413).
var (
	ErrRejected    = errors.New("branding: file rejected")
	ErrTooLarge    = errors.New("branding: file too large")
	ErrUnsupported = errors.New("branding: unsupported image type")
)

func reject(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRejected, fmt.Sprintf(format, a...))
}

// Limits.
const (
	MaxSVGBytes     = 512 << 10
	maxSVGDepth     = 32
	maxSVGElements  = 5000
	maxSVGAttrBytes = 64 << 10
	nsSVG           = "http://www.w3.org/2000/svg"
	nsXLink         = "http://www.w3.org/1999/xlink"
)

// Allow-lists. Everything else (script, foreignObject, style, animate, set,
// a, iframe, ...) is dropped together with its subtree.
var svgElements = set("svg", "g", "defs", "symbol", "use", "path", "rect", "circle", "ellipse", "line", "polyline",
	"polygon", "text", "tspan", "title", "desc", "linearGradient", "radialGradient", "stop", "clipPath", "mask",
	"image", "pattern", "marker")

var svgAttrs = set("id", "class", "x", "y", "x1", "y1", "x2", "y2", "cx", "cy", "r", "rx", "ry", "fx", "fy", "width",
	"height", "d", "points", "transform", "viewBox", "preserveAspectRatio", "fill", "fill-opacity", "fill-rule",
	"stroke", "stroke-width", "stroke-linecap", "stroke-linejoin", "stroke-miterlimit", "stroke-dasharray",
	"stroke-dashoffset", "stroke-opacity", "opacity", "color", "clip-path", "clip-rule", "mask", "offset",
	"stop-color", "stop-opacity", "gradientUnits", "gradientTransform", "spreadMethod", "patternUnits",
	"patternContentUnits", "patternTransform", "clipPathUnits", "maskUnits", "maskContentUnits", "font-family",
	"font-size", "font-style", "font-weight", "text-anchor", "dominant-baseline", "letter-spacing", "dx", "dy",
	"rotate", "textLength", "lengthAdjust", "marker-start", "marker-mid", "marker-end", "markerWidth",
	"markerHeight", "refX", "refY", "orient", "markerUnits", "display", "visibility", "style", "href", "xlink:href",
	"version", "xml:space", "vector-effect", "shape-rendering", "paint-order")

var styleProps = set("fill", "fill-opacity", "fill-rule", "stroke", "stroke-width", "stroke-linecap", "stroke-linejoin",
	"stroke-miterlimit", "stroke-dasharray", "stroke-dashoffset", "stroke-opacity", "opacity", "color", "stop-color",
	"stop-opacity", "font-family", "font-size", "font-style", "font-weight", "text-anchor", "display", "visibility",
	"clip-rule", "letter-spacing", "dominant-baseline", "shape-rendering", "paint-order", "vector-effect")

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

var dataImage = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[A-Za-z0-9+/=\s]+$`)

// SVGResult is a sanitised SVG.
type SVGResult struct {
	Data          []byte
	Width, Height int // of the final viewBox, 0 when unknown
	Trimmed       bool
}

type node struct {
	name  string
	attrs []xml.Attr // Name.Space "" (or "xlink" rendered by prefix below)
	kids  []*node
	text  string // character data (text nodes are children with name "")
}

// SanitizeSVG parses in with encoding/xml, keeps only allow-listed elements
// and attributes and re-serialises the tree. The input is never passed
// through. DOCTYPE and entity declarations are rejected outright (XXE, entity
// expansion), as is anything that does not parse.
func SanitizeSVG(in []byte) (*SVGResult, error) {
	if len(in) > MaxSVGBytes {
		return nil, ErrTooLarge
	}
	in = bytes.TrimPrefix(in, []byte("\xef\xbb\xbf"))
	dec := xml.NewDecoder(bytes.NewReader(in))
	dec.Strict = true
	dec.Entity = nil // only the five predefined entities
	var root *node
	var stack []*node // open kept nodes
	skip := 0         // depth of a dropped subtree
	elements := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, reject("not well-formed XML")
		}
		switch t := tok.(type) {
		case xml.Directive:
			return nil, reject("DOCTYPE and entity declarations are not allowed")
		case xml.ProcInst:
			if t.Target != "xml" { // xml-stylesheet etc.
				return nil, reject("processing instructions are not allowed")
			}
		case xml.StartElement:
			elements++
			if elements > maxSVGElements {
				return nil, ErrTooLarge
			}
			if skip > 0 {
				skip++
				continue
			}
			if len(stack) >= maxSVGDepth {
				return nil, ErrTooLarge
			}
			if root == nil && (t.Name.Local != "svg" || (t.Name.Space != nsSVG && t.Name.Space != "")) {
				return nil, reject("root element is not svg")
			}
			if (t.Name.Space != nsSVG && t.Name.Space != "") || !svgElements[t.Name.Local] {
				skip = 1
				continue
			}
			n := &node{name: t.Name.Local, attrs: cleanAttrs(t)}
			if n.name == "use" && !hasAttr(n, "href") && !hasAttr(n, "xlink:href") {
				skip = 1
				continue
			}
			if n.name == "image" && !hasAttr(n, "href") && !hasAttr(n, "xlink:href") {
				skip = 1
				continue
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if skip > 0 || len(stack) == 0 {
				continue
			}
			p := stack[len(stack)-1]
			switch p.name {
			case "text", "tspan", "title", "desc":
				if s := string(t); strings.TrimSpace(s) != "" {
					p.kids = append(p.kids, &node{text: s})
				}
			}
		}
	}
	if root == nil {
		return nil, reject("empty document")
	}
	res := &SVGResult{}
	res.Trimmed = fitViewBox(root)
	if vb := parseViewBox(attrOf(root, "viewBox")); vb != nil {
		res.Width, res.Height = int(math.Ceil(vb[2])), int(math.Ceil(vb[3]))
	}
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	write(&buf, root, true)
	res.Data = buf.Bytes()
	return res, nil
}

func hasAttr(n *node, name string) bool { return attrOf(n, name) != "" }

func attrOf(n *node, name string) string {
	for _, a := range n.attrs {
		if attrName(a) == name {
			return a.Value
		}
	}
	return ""
}

func setAttr(n *node, name, val string) {
	for i, a := range n.attrs {
		if attrName(a) == name {
			n.attrs[i].Value = val
			return
		}
	}
	n.attrs = append(n.attrs, xml.Attr{Name: xml.Name{Local: name}, Value: val})
}

func delAttr(n *node, name string) {
	out := n.attrs[:0]
	for _, a := range n.attrs {
		if attrName(a) != name {
			out = append(out, a)
		}
	}
	n.attrs = out
}

// attrName gives the canonical attribute name; xlink attributes are rendered
// with the fixed "xlink:" prefix.
func attrName(a xml.Attr) string {
	switch a.Name.Space {
	case "":
		return a.Name.Local
	case nsXLink:
		return "xlink:" + a.Name.Local
	case "http://www.w3.org/XML/1998/namespace", "xml":
		return "xml:" + a.Name.Local
	}
	return "\x00" + a.Name.Space + ":" + a.Name.Local // never allow-listed
}

func cleanAttrs(t xml.StartElement) []xml.Attr {
	var out []xml.Attr
	total := 0
	for _, a := range t.Attr {
		name := attrName(a)
		total += len(a.Value)
		if total > maxSVGAttrBytes {
			return nil
		}
		if !svgAttrs[name] || strings.HasPrefix(strings.ToLower(name), "on") {
			continue
		}
		val := a.Value
		switch name {
		case "href", "xlink:href":
			v := strings.TrimSpace(val)
			isImage := t.Name.Local == "image"
			switch {
			case strings.HasPrefix(v, "#") && !isImage:
			case isImage && dataImage.MatchString(v):
			default:
				continue
			}
			val = v
		case "style":
			if val = cleanStyle(val); val == "" {
				continue
			}
		default:
			if !safeValue(val) {
				continue
			}
		}
		out = append(out, xml.Attr{Name: xml.Name{Space: a.Name.Space, Local: a.Name.Local}, Value: val})
	}
	return out
}

// safeValue rejects script-capable values: javascript: and data: schemes,
// expression(), @import, and url() pointing anywhere but a local fragment.
func safeValue(v string) bool {
	l := strings.ToLower(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return -1
		}
		return r
	}, v))
	for _, bad := range []string{"javascript:", "vbscript:", "data:", "expression(", "@import", "<script", "&#"} {
		if strings.Contains(l, bad) {
			return false
		}
	}
	for i := 0; ; {
		j := strings.Index(l[i:], "url(")
		if j < 0 {
			break
		}
		rest := strings.TrimLeft(l[i+j+4:], `'"`)
		if !strings.HasPrefix(rest, "#") {
			return false
		}
		i += j + 4
	}
	return true
}

func cleanStyle(s string) string {
	var keep []string
	for _, d := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(d, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if styleProps[k] && safeValue(v) {
			keep = append(keep, k+":"+v)
		}
	}
	return strings.Join(keep, ";")
}

func write(b *bytes.Buffer, n *node, root bool) {
	if n.name == "" {
		_ = xml.EscapeText(b, []byte(n.text))
		return
	}
	b.WriteString("<" + n.name)
	if root {
		b.WriteString(` xmlns="` + nsSVG + `" xmlns:xlink="` + nsXLink + `"`)
	}
	for _, a := range n.attrs {
		b.WriteString(" " + attrName(a) + `="`)
		_ = xml.EscapeText(b, []byte(a.Value))
		b.WriteString(`"`)
	}
	if len(n.kids) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	for _, k := range n.kids {
		write(b, k, false)
	}
	b.WriteString("</" + n.name + ">")
}

// ---------------------------------------------------------------- viewBox

func parseViewBox(s string) []float64 {
	f := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
	if len(f) != 4 {
		return nil
	}
	out := make([]float64, 4)
	for i := range f {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		out[i] = v
	}
	if out[2] <= 0 || out[3] <= 0 {
		return nil
	}
	return out
}

func parseLen(s string) (float64, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "px")
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && v > 0
}

type bounds struct {
	minX, minY, maxX, maxY float64
	ok                     bool
}

func (b *bounds) add(x, y float64) {
	if !b.ok {
		b.minX, b.maxX, b.minY, b.maxY, b.ok = x, x, y, y, true
		return
	}
	b.minX, b.maxX = math.Min(b.minX, x), math.Max(b.maxX, x)
	b.minY, b.maxY = math.Min(b.minY, y), math.Max(b.maxY, y)
}

// fitViewBox rewrites the root viewBox to the content bounds when every
// element is a simple untransformed shape; otherwise the original viewBox is
// kept (and one is synthesised from width/height when missing). It reports
// whether the viewBox was tightened.
func fitViewBox(root *node) bool {
	if parseViewBox(attrOf(root, "viewBox")) == nil {
		w, ok1 := parseLen(attrOf(root, "width"))
		h, ok2 := parseLen(attrOf(root, "height"))
		if ok1 && ok2 {
			setAttr(root, "viewBox", fmt.Sprintf("0 0 %s %s", num(w), num(h)))
		}
	}
	var bb bounds
	if !collect(root, &bb, true) || !bb.ok {
		return false
	}
	w, h := bb.maxX-bb.minX, bb.maxY-bb.minY
	if w <= 0 || h <= 0 {
		return false
	}
	setAttr(root, "viewBox", fmt.Sprintf("%s %s %s %s", num(bb.minX), num(bb.minY), num(w), num(h)))
	setAttr(root, "width", num(math.Ceil(w)))
	setAttr(root, "height", num(math.Ceil(h)))
	return true
}

func num(f float64) string { return strconv.FormatFloat(math.Round(f*1000)/1000, 'f', -1, 64) }

var numRe = regexp.MustCompile(`[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?`)

func floats(s string) []float64 {
	var out []float64
	for _, m := range numRe.FindAllString(s, -1) {
		v, _ := strconv.ParseFloat(m, 64)
		out = append(out, v)
	}
	return out
}

func attrF(n *node, name string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(attrOf(n, name)), 64)
	return v
}

// collect accumulates bounds; false means the bounds cannot be computed
// reliably (transforms, text, images, arcs, percentages, use, ...).
func collect(n *node, bb *bounds, isRoot bool) bool {
	if hasAttr(n, "transform") || hasAttr(n, "clip-path") || hasAttr(n, "mask") {
		return false
	}
	pad := 0.0
	if st := attrOf(n, "stroke"); st != "" && st != "none" {
		pad = 0.5
		if w, ok := parseLen(attrOf(n, "stroke-width")); ok {
			pad = w / 2
		}
		if attrOf(n, "stroke-linejoin") == "" || attrOf(n, "stroke-linejoin") == "miter" {
			pad *= 1.5 // miter joins can overshoot
		}
	}
	if strings.Contains(attrOf(n, "style"), "stroke") {
		return false
	}
	for _, v := range []string{"x", "y", "width", "height", "cx", "cy", "r", "rx", "ry", "x1", "y1", "x2", "y2"} {
		if s := strings.TrimSpace(attrOf(n, v)); s != "" && n.name != "svg" {
			if _, err := strconv.ParseFloat(strings.TrimSuffix(s, "px"), 64); err != nil {
				return false
			}
		}
	}
	switch n.name {
	case "svg", "g", "defs":
	case "rect":
		x, y, w, h := attrF(n, "x"), attrF(n, "y"), attrF(n, "width"), attrF(n, "height")
		if w <= 0 || h <= 0 {
			return false
		}
		bb.add(x-pad, y-pad)
		bb.add(x+w+pad, y+h+pad)
	case "circle":
		cx, cy, r := attrF(n, "cx"), attrF(n, "cy"), attrF(n, "r")
		bb.add(cx-r-pad, cy-r-pad)
		bb.add(cx+r+pad, cy+r+pad)
	case "ellipse":
		cx, cy, rx, ry := attrF(n, "cx"), attrF(n, "cy"), attrF(n, "rx"), attrF(n, "ry")
		bb.add(cx-rx-pad, cy-ry-pad)
		bb.add(cx+rx+pad, cy+ry+pad)
	case "line":
		bb.add(attrF(n, "x1")-pad, attrF(n, "y1")-pad)
		bb.add(attrF(n, "x2")+pad, attrF(n, "y2")+pad)
		bb.add(attrF(n, "x1")+pad, attrF(n, "y1")+pad)
		bb.add(attrF(n, "x2")-pad, attrF(n, "y2")-pad)
	case "polyline", "polygon":
		f := floats(attrOf(n, "points"))
		if len(f) < 4 {
			return false
		}
		for i := 0; i+1 < len(f); i += 2 {
			bb.add(f[i]-pad, f[i+1]-pad)
			bb.add(f[i]+pad, f[i+1]+pad)
		}
	case "path":
		if !pathBounds(attrOf(n, "d"), bb, pad) {
			return false
		}
	case "linearGradient", "radialGradient", "stop", "title", "desc":
		return true // no geometry; children irrelevant
	default: // text, image, use, symbol, pattern, marker, mask, clipPath, ...
		return false
	}
	for _, k := range n.kids {
		if k.name == "" {
			continue
		}
		if !collect(k, bb, false) {
			return false
		}
	}
	return true
}

// pathBounds walks the path data using control points (a superset of the
// true bounds, never smaller). Arcs make it bail out.
func pathBounds(d string, bb *bounds, pad float64) bool {
	var cx, cy, sx, sy float64
	i := 0
	var cmd byte
	n := len(d)
	readNums := func(count int) ([]float64, bool) {
		out := make([]float64, 0, count)
		for len(out) < count {
			for i < n && (d[i] == ' ' || d[i] == ',' || d[i] == '\n' || d[i] == '\t' || d[i] == '\r') {
				i++
			}
			m := numRe.FindString(d[i:])
			if m == "" || !strings.HasPrefix(d[i:], m) {
				return nil, false
			}
			v, _ := strconv.ParseFloat(m, 64)
			out = append(out, v)
			i += len(m)
		}
		return out, true
	}
	add := func(x, y float64) { bb.add(x-pad, y-pad); bb.add(x+pad, y+pad) }
	for i < n {
		for i < n && (d[i] == ' ' || d[i] == ',' || d[i] == '\n' || d[i] == '\t' || d[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		if c := d[i]; (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			cmd = c
			i++
			if cmd == 'z' || cmd == 'Z' {
				cx, cy = sx, sy
				continue
			}
		} else if cmd == 0 {
			return false
		} else if cmd == 'M' {
			cmd = 'L'
		} else if cmd == 'm' {
			cmd = 'l'
		}
		rel := cmd >= 'a'
		var v []float64
		var ok bool
		switch cmd | 0x20 {
		case 'm', 'l', 't':
			if v, ok = readNums(2); !ok {
				return false
			}
			x, y := v[0], v[1]
			if rel {
				x, y = cx+x, cy+y
			}
			cx, cy = x, y
			add(cx, cy)
			if (cmd | 0x20) == 'm' {
				sx, sy = cx, cy
			}
		case 'h':
			if v, ok = readNums(1); !ok {
				return false
			}
			if rel {
				cx += v[0]
			} else {
				cx = v[0]
			}
			add(cx, cy)
		case 'v':
			if v, ok = readNums(1); !ok {
				return false
			}
			if rel {
				cy += v[0]
			} else {
				cy = v[0]
			}
			add(cx, cy)
		case 'c':
			if v, ok = readNums(6); !ok {
				return false
			}
			for k := 0; k < 6; k += 2 {
				x, y := v[k], v[k+1]
				if rel {
					x, y = cx+x, cy+y
				}
				add(x, y)
				if k == 4 {
					cx, cy = x, y
				}
			}
		case 's', 'q':
			if v, ok = readNums(4); !ok {
				return false
			}
			for k := 0; k < 4; k += 2 {
				x, y := v[k], v[k+1]
				if rel {
					x, y = cx+x, cy+y
				}
				add(x, y)
				if k == 2 {
					cx, cy = x, y
				}
			}
		default: // arcs and anything unknown
			return false
		}
	}
	return bb.ok
}
