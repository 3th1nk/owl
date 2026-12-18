// Package raster implements PDF page rasterization (P3 renderer): it draws a
// PDF page to a bitmap at OCR-service fidelity -- path fill/stroke, images and
// inline images, Form XObjects, clipping and basic alpha blending; text is
// drawn with embedded font outlines or base14 substitute fonts. Semantics
// follow ISO 32000 chapters 8/9; fault tolerance follows hayro (Apache-2.0).
package raster

import "math"

// matrix is a PDF affine matrix [a b c d e f] (row-vector convention):
// x' = a*x + c*y + e, y' = b*x + d*y + f.
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

func translate(tx, ty float64) matrix { return matrix{1, 0, 0, 1, tx, ty} }

func scale(sx, sy float64) matrix { return matrix{sx, 0, 0, sy, 0, 0} }

// mul returns a * b (apply a first, then b).
func mul(a, b matrix) matrix {
	return matrix{
		a[0]*b[0] + a[1]*b[2],
		a[0]*b[1] + a[1]*b[3],
		a[2]*b[0] + a[3]*b[2],
		a[2]*b[1] + a[3]*b[3],
		a[4]*b[0] + a[5]*b[2] + b[4],
		a[4]*b[1] + a[5]*b[3] + b[5],
	}
}

func (m matrix) apply(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

// invert returns the inverse matrix; reports false for singular matrices.
func (m matrix) invert() (matrix, bool) {
	det := m[0]*m[3] - m[1]*m[2]
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return identity, false
	}
	inv := 1 / det
	return matrix{
		m[3] * inv,
		-m[1] * inv,
		-m[2] * inv,
		m[0] * inv,
		(m[2]*m[5] - m[3]*m[4]) * inv,
		(m[1]*m[4] - m[0]*m[5]) * inv,
	}, true
}

// scaleFactor returns the matrix's average linear scale (square root of the
// area scale), used to convert user-space line width/dash to device pixels.
func (m matrix) scaleFactor() float64 {
	det := math.Abs(m[0]*m[3] - m[1]*m[2])
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return 1
	}
	return math.Sqrt(det)
}
