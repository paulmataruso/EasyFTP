// SPDX-License-Identifier: AGPL-3.0-only

package esign

import (
	"fmt"
	"math"
)

// Field is the box to sign in. Page is 1-based. X, Y, W and H are fractions
// (0..1) of the page as a viewer displays it (the crop box after /Rotate, which
// is what pdf.js renders), measured from the TOP-LEFT corner; X, Y is the box's
// top-left corner.
type Field struct {
	Page int     `json:"page"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// Smallest usable box, as fractions of the page.
const (
	MinW = 0.03
	MinH = 0.01
	eps  = 1e-6
)

// FieldError names the bad member of a Field.
type FieldError struct{ Name, Msg string }

func (e *FieldError) Error() string { return fmt.Sprintf("field.%s: %s", e.Name, e.Msg) }

// Validate checks the box against a document of pages pages.
func (f Field) Validate(pages int) error {
	if f.Page < 1 || f.Page > pages {
		return &FieldError{"page", fmt.Sprintf("The page must be between 1 and %d", pages)}
	}
	for _, v := range []struct {
		name string
		v    float64
		min  float64
	}{{"x", f.X, 0}, {"y", f.Y, 0}, {"w", f.W, MinW}, {"h", f.H, MinH}} {
		if math.IsNaN(v.v) || math.IsInf(v.v, 0) || v.v < v.min || v.v > 1 {
			return &FieldError{v.name, fmt.Sprintf("Use a fraction of the page from %g to 1", v.min)}
		}
	}
	if f.X+f.W > 1+eps {
		return &FieldError{"w", "The box runs off the right edge of the page"}
	}
	if f.Y+f.H > 1+eps {
		return &FieldError{"h", "The box runs off the bottom of the page"}
	}
	return nil
}
