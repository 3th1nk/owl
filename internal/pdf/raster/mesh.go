package raster

import (
	"errors"
	"math"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Mesh shading (ShadingType 4-7): free/lattice Gouraud triangle meshes and
// Coons/tensor-product Bezier patches. Decoding and subdivision follow pdf.js
// (pattern.js MeshShading); rendering accumulates per-triangle barycentric
// color interpolation into the mesh and blends once.

type meshVertex struct {
	x, y float64
	c    rgbColor
}

type meshTri [3]int

type meshData struct {
	verts []meshVertex
	tris  []meshTri
}

type meshCoord struct{ x, y float64 }

// meshBitReader is a big-endian bit reader (coordinates/components/flag fields).
type meshBitReader struct {
	data []byte
	pos  int
	buf  uint64
	n    uint
}

func (mr *meshBitReader) hasData() bool { return mr.pos < len(mr.data) }

func (mr *meshBitReader) align() {
	mr.buf = 0
	mr.n = 0
}

func (mr *meshBitReader) readBits(n uint) (uint32, bool) {
	if n == 0 {
		return 0, true
	}
	if n > 32 {
		return 0, false
	}
	for mr.n < n {
		if mr.pos >= len(mr.data) {
			return 0, false
		}
		mr.buf = (mr.buf << 8) | uint64(mr.data[mr.pos])
		mr.pos++
		mr.n += 8
	}
	mr.n -= n
	v := uint32((mr.buf >> mr.n) & ((uint64(1) << n) - 1))
	if mr.n == 0 {
		mr.buf = 0
	} else {
		mr.buf &= (uint64(1) << mr.n) - 1
	}
	return v, true
}

type meshParser struct {
	mr        *meshBitReader
	decode    []float64
	coordBits int
	compBits  int
	cs        colorSpace
	fn        shadeFunc
	outN      int
	compsBuf  []float64
	fnIn      [1]float64
}

func (mp *meshParser) decodeAt(i int, def float64) float64 {
	if i >= 0 && i < len(mp.decode) {
		return mp.decode[i]
	}
	return def
}

func (mp *meshParser) readCoord() (float64, float64, bool) {
	bits := uint(mp.coordBits)
	xi, ok := mp.mr.readBits(bits)
	if !ok {
		return 0, 0, false
	}
	yi, ok := mp.mr.readBits(bits)
	if !ok {
		return 0, 0, false
	}
	scale := 1 / float64((uint64(1)<<bits)-1)
	xlo, xhi := mp.decodeAt(0, 0), mp.decodeAt(1, 1)
	ylo, yhi := mp.decodeAt(2, 0), mp.decodeAt(3, 1)
	return float64(xi)*scale*(xhi-xlo) + xlo, float64(yi)*scale*(yhi-ylo) + ylo, true
}

func (mp *meshParser) readColor() (rgbColor, bool) {
	bits := uint(mp.compBits)
	scale := 1 / float64((uint64(1)<<bits)-1)
	if mp.fn != nil {
		raw, ok := mp.mr.readBits(bits)
		if !ok {
			return rgbColor{}, false
		}
		lo, hi := mp.decodeAt(4, 0), mp.decodeAt(5, 1)
		mp.fnIn[0] = float64(raw)*scale*(hi-lo) + lo
		if cap(mp.compsBuf) < mp.outN {
			mp.compsBuf = make([]float64, mp.outN)
		}
		out := mp.compsBuf[:mp.outN]
		mp.fn.eval(mp.fnIn[:], out)
		return csValsToRGB(mp.cs, out), true
	}
	if cap(mp.compsBuf) < mp.outN {
		mp.compsBuf = make([]float64, mp.outN)
	}
	comps := mp.compsBuf[:mp.outN]
	for i := 0; i < mp.outN; i++ {
		raw, ok := mp.mr.readBits(bits)
		if !ok {
			return rgbColor{}, false
		}
		lo, hi := mp.decodeAt(4+2*i, 0), mp.decodeAt(5+2*i, 1)
		comps[i] = float64(raw)*scale*(hi-lo) + lo
	}
	return csValsToRGB(mp.cs, comps), true
}

// parseMeshShading decodes ShadingType 4-7 stream data into sh.mesh.
func (r *renderer) parseMeshShading(sh *shading, stm *syntax.Stream, st int) error {
	dict := stm.Dict
	bpc := int(intOf(r.resolve(dict.Get("BitsPerCoordinate"))))
	switch bpc {
	case 1, 2, 4, 8, 12, 16, 24, 32:
	default:
		return errors.New("shading: invalid BitsPerCoordinate")
	}
	bpcComp := int(intOf(r.resolve(dict.Get("BitsPerComponent"))))
	switch bpcComp {
	case 1, 2, 4, 8, 12, 16:
	default:
		return errors.New("shading: invalid BitsPerComponent")
	}
	bpf := 0
	if st != 5 {
		bpf = int(intOf(r.resolve(dict.Get("BitsPerFlag"))))
		switch bpf {
		case 2, 4, 8:
		default:
			return errors.New("shading: invalid BitsPerFlag")
		}
	}
	data := r.pdf.ReadStreamData(stm)
	if len(data) == 0 {
		return errors.New("shading: empty mesh data")
	}
	mp := &meshParser{
		mr:        &meshBitReader{data: data},
		decode:    r.floatArray(dict.Get("Decode")),
		coordBits: bpc,
		compBits:  bpcComp,
		cs:        sh.cs,
		fn:        sh.fn,
		outN:      r.outComps(sh.cs),
	}
	switch st {
	case 4:
		sh.mesh = mp.parseType4(bpf)
	case 5:
		vpr := int(intOf(r.resolve(dict.Get("VerticesPerRow"))))
		if vpr < 2 {
			return errors.New("shading: invalid VerticesPerRow")
		}
		sh.mesh = mp.parseType5(vpr)
	case 6, 7:
		coords, colors, patches, err := mp.parsePatches(st, bpf)
		if err != nil {
			return err
		}
		sh.mesh = buildPatchMesh(coords, colors, patches)
	default:
		return errors.New("shading: invalid mesh type")
	}
	return nil
}

func (mp *meshParser) parseType4(bpf int) *meshData {
	verts := make([]meshVertex, 0, 256)
	flat := make([]int, 0, 768)
	verticesLeft := 0
	for mp.mr.hasData() {
		f, ok := mp.mr.readBits(uint(bpf))
		if !ok {
			break
		}
		x, y, ok := mp.readCoord()
		if !ok {
			break
		}
		col, ok := mp.readColor()
		if !ok {
			break
		}
		if verticesLeft == 0 {
			switch f {
			case 0:
				verticesLeft = 3
			case 1:
				if len(flat) < 2 {
					continue
				}
				flat = append(flat, flat[len(flat)-2], flat[len(flat)-1])
				verticesLeft = 1
			case 2:
				if len(flat) < 3 {
					continue
				}
				flat = append(flat, flat[len(flat)-3], flat[len(flat)-1])
				verticesLeft = 1
			}
		}
		idx := len(verts)
		verts = append(verts, meshVertex{x: x, y: y, c: col})
		flat = append(flat, idx)
		verticesLeft--
		mp.mr.align()
	}
	out := &meshData{verts: verts}
	for i := 0; i+2 < len(flat); i += 3 {
		out.tris = append(out.tris, meshTri{flat[i], flat[i+1], flat[i+2]})
	}
	return out
}

func (mp *meshParser) parseType5(vpr int) *meshData {
	verts := make([]meshVertex, 0, 256)
	for mp.mr.hasData() {
		x, y, ok := mp.readCoord()
		if !ok {
			break
		}
		col, ok := mp.readColor()
		if !ok {
			break
		}
		verts = append(verts, meshVertex{x: x, y: y, c: col})
	}
	out := &meshData{verts: verts}
	rows := len(verts) / vpr
	for i := 0; i+1 < rows; i++ {
		for j := 0; j+1 < vpr; j++ {
			q := i*vpr + j
			out.tris = append(out.tris,
				meshTri{q, q + 1, q + vpr},
				meshTri{q + 1, q + vpr + 1, q + vpr})
		}
	}
	return out
}

type patchRef struct {
	ps [16]int
	cs [4]int
}

func (mp *meshParser) parsePatches(st, bpf int) ([]meshCoord, []rgbColor, []patchRef, error) {
	coords := make([]meshCoord, 0, 256)
	colors := make([]rgbColor, 0, 128)
	var patches []patchRef
	var ps [16]int
	var cs [4]int
	at := func(idx int) meshCoord {
		if idx >= 0 && idx < len(coords) {
			return coords[idx]
		}
		return meshCoord{}
	}
	for mp.mr.hasData() {
		f, ok := mp.mr.readBits(uint(bpf))
		if !ok {
			break
		}
		if f > 3 {
			return nil, nil, nil, errors.New("shading: invalid patch flag")
		}
		pi := len(coords)
		nCoords := 16
		if st == 6 {
			nCoords = 12
		}
		if f != 0 {
			if st == 6 {
				nCoords = 8
			} else {
				nCoords = 12
			}
		}
		for i := 0; i < nCoords; i++ {
			x, y, ok := mp.readCoord()
			if !ok {
				return nil, nil, nil, errors.New("shading: truncated patch coordinates")
			}
			coords = append(coords, meshCoord{x, y})
		}
		ci := len(colors)
		nCols := 4
		if f != 0 {
			nCols = 2
		}
		for i := 0; i < nCols; i++ {
			c, ok := mp.readColor()
			if !ok {
				return nil, nil, nil, errors.New("shading: truncated patch colors")
			}
			colors = append(colors, c)
		}
		var tmp1, tmp2, tmp3, tmp4 int
		switch f {
		case 0:
			ps[12] = pi + 3
			ps[13] = pi + 4
			ps[14] = pi + 5
			ps[15] = pi + 6
			ps[8] = pi + 2
			ps[11] = pi + 7
			ps[4] = pi + 1
			ps[7] = pi + 8
			ps[0] = pi
			ps[1] = pi + 11
			ps[2] = pi + 10
			ps[3] = pi + 9
			if st == 7 {
				ps[9] = pi + 13
				ps[10] = pi + 14
				ps[5] = pi + 12
				ps[6] = pi + 15
			}
			cs[2] = ci + 1
			cs[3] = ci + 2
			cs[0] = ci
			cs[1] = ci + 3
		case 1:
			tmp1, tmp2, tmp3, tmp4 = ps[12], ps[13], ps[14], ps[15]
			ps[12] = tmp4
			ps[13] = pi
			ps[14] = pi + 1
			ps[15] = pi + 2
			ps[8] = tmp3
			ps[11] = pi + 3
			ps[4] = tmp2
			ps[7] = pi + 4
			ps[0] = tmp1
			ps[1] = pi + 7
			ps[2] = pi + 6
			ps[3] = pi + 5
			if st == 7 {
				ps[9] = pi + 9
				ps[10] = pi + 10
				ps[5] = pi + 8
				ps[6] = pi + 11
			}
			tmp1, tmp2 = cs[2], cs[3]
			cs[2] = tmp2
			cs[3] = ci
			cs[0] = tmp1
			cs[1] = ci + 1
		case 2:
			tmp1, tmp2 = ps[15], ps[11]
			ps[12] = ps[3]
			ps[13] = pi
			ps[14] = pi + 1
			ps[15] = pi + 2
			ps[8] = ps[7]
			ps[11] = pi + 3
			ps[4] = tmp2
			ps[7] = pi + 4
			ps[0] = tmp1
			ps[1] = pi + 7
			ps[2] = pi + 6
			ps[3] = pi + 5
			if st == 7 {
				ps[9] = pi + 9
				ps[10] = pi + 10
				ps[5] = pi + 8
				ps[6] = pi + 11
			}
			tmp1 = cs[3]
			cs[2] = cs[1]
			cs[3] = ci
			cs[0] = tmp1
			cs[1] = ci + 1
		case 3:
			ps[12] = ps[0]
			ps[13] = pi
			ps[14] = pi + 1
			ps[15] = pi + 2
			ps[8] = ps[1]
			ps[11] = pi + 3
			ps[4] = ps[2]
			ps[7] = pi + 4
			ps[0] = ps[3]
			ps[1] = pi + 7
			ps[2] = pi + 6
			ps[3] = pi + 5
			if st == 7 {
				ps[9] = pi + 9
				ps[10] = pi + 10
				ps[5] = pi + 8
				ps[6] = pi + 11
			}
			cs[2] = cs[0]
			cs[3] = ci
			cs[0] = cs[1]
			cs[1] = ci + 1
		}
		if st == 6 {
			// Synthesize the 4 interior control points from the four boundary curves via the Coons formula
			c11 := func() meshCoord {
				a0, a15, a4, a1 := at(ps[0]), at(ps[15]), at(ps[4]), at(ps[1])
				a12, a3, a13, a7 := at(ps[12]), at(ps[3]), at(ps[13]), at(ps[7])
				return meshCoord{
					x: (-4*a0.x - a15.x + 6*(a4.x+a1.x) - 2*(a12.x+a3.x) + 3*(a13.x+a7.x)) / 9,
					y: (-4*a0.y - a15.y + 6*(a4.y+a1.y) - 2*(a12.y+a3.y) + 3*(a13.y+a7.y)) / 9,
				}
			}
			c21 := func() meshCoord {
				a3, a12, a2, a7 := at(ps[3]), at(ps[12]), at(ps[2]), at(ps[7])
				a0, a15, a4, a14 := at(ps[0]), at(ps[15]), at(ps[4]), at(ps[14])
				return meshCoord{
					x: (-4*a3.x - a12.x + 6*(a2.x+a7.x) - 2*(a0.x+a15.x) + 3*(a4.x+a14.x)) / 9,
					y: (-4*a3.y - a12.y + 6*(a2.y+a7.y) - 2*(a0.y+a15.y) + 3*(a4.y+a14.y)) / 9,
				}
			}
			c12 := func() meshCoord {
				a12, a3, a8, a13 := at(ps[12]), at(ps[3]), at(ps[8]), at(ps[13])
				a0, a15, a11, a1 := at(ps[0]), at(ps[15]), at(ps[11]), at(ps[1])
				return meshCoord{
					x: (-4*a12.x - a3.x + 6*(a8.x+a13.x) - 2*(a0.x+a15.x) + 3*(a11.x+a1.x)) / 9,
					y: (-4*a12.y - a3.y + 6*(a8.y+a13.y) - 2*(a0.y+a15.y) + 3*(a11.y+a1.y)) / 9,
				}
			}
			c22 := func() meshCoord {
				a15, a0, a11, a14 := at(ps[15]), at(ps[0]), at(ps[11]), at(ps[14])
				a12, a3, a2, a8 := at(ps[12]), at(ps[3]), at(ps[2]), at(ps[8])
				return meshCoord{
					x: (-4*a15.x - a0.x + 6*(a11.x+a14.x) - 2*(a12.x+a3.x) + 3*(a2.x+a8.x)) / 9,
					y: (-4*a15.y - a0.y + 6*(a11.y+a14.y) - 2*(a12.y+a3.y) + 3*(a2.y+a8.y)) / 9,
				}
			}
			ps[5] = len(coords)
			coords = append(coords, c11())
			ps[6] = len(coords)
			coords = append(coords, c21())
			ps[9] = len(coords)
			coords = append(coords, c12())
			ps[10] = len(coords)
			coords = append(coords, c22())
		}
		patches = append(patches, patchRef{ps: ps, cs: cs})
	}
	return coords, colors, patches, nil
}

func buildPatchMesh(coords []meshCoord, colors []rgbColor, patches []patchRef) *meshData {
	out := &meshData{}
	if len(patches) == 0 {
		return out
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range coords {
		if c.x < minX {
			minX = c.x
		}
		if c.x > maxX {
			maxX = c.x
		}
		if c.y < minY {
			minY = c.y
		}
		if c.y > maxY {
			maxY = c.y
		}
	}
	bw, bh := maxX-minX, maxY-minY
	splitCount := func(extent, total float64) int {
		if total <= 1e-12 || extent <= 0 {
			return 3
		}
		n := int(math.Ceil(extent * 20 / total))
		if n < 3 {
			n = 3
		}
		if n > 20 {
			n = 20
		}
		return n
	}
	at := func(idx int) meshCoord {
		if idx >= 0 && idx < len(coords) {
			return coords[idx]
		}
		return meshCoord{}
	}
	colAt := func(idx int) rgbColor {
		if idx >= 0 && idx < len(colors) {
			return colors[idx]
		}
		return rgbColor{}
	}
	bernstein := func(t float64) [4]float64 {
		om := 1 - t
		return [4]float64{om * om * om, 3 * t * om * om, 3 * t * t * om, t * t * t}
	}
	clampByte := func(v int) uint8 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	for _, p := range patches {
		var ctrl [16]meshCoord
		for q := 0; q < 16; q++ {
			ctrl[q] = at(p.ps[q])
		}
		cc := [4]rgbColor{colAt(p.cs[0]), colAt(p.cs[1]), colAt(p.cs[2]), colAt(p.cs[3])}
		fx0 := math.Min(math.Min(ctrl[0].x, ctrl[3].x), math.Min(ctrl[12].x, ctrl[15].x))
		fx1 := math.Max(math.Max(ctrl[0].x, ctrl[3].x), math.Max(ctrl[12].x, ctrl[15].x))
		fy0 := math.Min(math.Min(ctrl[0].y, ctrl[3].y), math.Min(ctrl[12].y, ctrl[15].y))
		fy1 := math.Max(math.Max(ctrl[0].y, ctrl[3].y), math.Max(ctrl[12].y, ctrl[15].y))
		splitX := splitCount(fx1-fx0, bw)
		splitY := splitCount(fy1-fy0, bh)
		cols := splitX + 1
		base := len(out.verts)
		for row := 0; row <= splitY; row++ {
			bRow := bernstein(float64(row) / float64(splitY))
			c0, c1, c2, c3 := cc[0], cc[1], cc[2], cc[3]
			cl := [3]int{
				(int(c0.r)*(splitY-row) + int(c2.r)*row) / splitY,
				(int(c0.g)*(splitY-row) + int(c2.g)*row) / splitY,
				(int(c0.b)*(splitY-row) + int(c2.b)*row) / splitY,
			}
			cr := [3]int{
				(int(c1.r)*(splitY-row) + int(c3.r)*row) / splitY,
				(int(c1.g)*(splitY-row) + int(c3.g)*row) / splitY,
				(int(c1.b)*(splitY-row) + int(c3.b)*row) / splitY,
			}
			for col := 0; col <= splitX; col++ {
				if (row == 0 || row == splitY) && (col == 0 || col == splitX) {
					var v meshVertex
					var c rgbColor
					switch {
					case row == 0 && col == 0:
						v.x, v.y, c = ctrl[0].x, ctrl[0].y, cc[0]
					case row == 0 && col == splitX:
						v.x, v.y, c = ctrl[3].x, ctrl[3].y, cc[1]
					case row == splitY && col == 0:
						v.x, v.y, c = ctrl[12].x, ctrl[12].y, cc[2]
					default:
						v.x, v.y, c = ctrl[15].x, ctrl[15].y, cc[3]
					}
					v.c = c
					out.verts = append(out.verts, v)
					continue
				}
				bCol := bernstein(float64(col) / float64(splitX))
				var x, y float64
				for i := 0; i < 4; i++ {
					for j := 0; j < 4; j++ {
						m := bRow[i] * bCol[j]
						c := ctrl[i*4+j]
						x += c.x * m
						y += c.y * m
					}
				}
				out.verts = append(out.verts, meshVertex{
					x: x, y: y,
					c: rgbColor{
						r: clampByte((cl[0]*(splitX-col) + cr[0]*col) / splitX),
						g: clampByte((cl[1]*(splitX-col) + cr[1]*col) / splitX),
						b: clampByte((cl[2]*(splitX-col) + cr[2]*col) / splitX),
					},
				})
			}
		}
		for row := 0; row < splitY; row++ {
			for col := 0; col < splitX; col++ {
				q := base + row*cols + col
				out.tris = append(out.tris,
					meshTri{q, q + 1, q + cols},
					meshTri{q + 1, q + cols + 1, q + cols})
			}
		}
	}
	return out
}

// meshAccum accumulates color/coverage per pixel under 2x2 subsampling.
type meshAccum struct {
	w, r, g, b float32
}

// paintMeshShading rasterizes the mesh shading triangle net into the current clip region and blends it in one pass.
func (r *renderer) paintMeshShading(sh *shading, shadeToDev matrix, clip *clipMask, pathCov *coverage, alpha float64, mode blendMode) {
	if sh == nil || sh.mesh == nil || alpha <= 0 || len(sh.mesh.tris) == 0 {
		return
	}
	x0, y0, x1, y1 := 0, 0, r.cw, r.ch
	if clip != nil {
		if clip.x0 > x0 {
			x0 = clip.x0
		}
		if clip.y0 > y0 {
			y0 = clip.y0
		}
		if clip.x1 < x1 {
			x1 = clip.x1
		}
		if clip.y1 < y1 {
			y1 = clip.y1
		}
	}
	if pathCov != nil {
		if pathCov.x0 > x0 {
			x0 = pathCov.x0
		}
		if pathCov.y0 > y0 {
			y0 = pathCov.y0
		}
		if pathCov.x0+pathCov.w < x1 {
			x1 = pathCov.x0 + pathCov.w
		}
		if pathCov.y0+pathCov.h < y1 {
			y1 = pathCov.y0 + pathCov.h
		}
	}
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > r.cw {
		x1 = r.cw
	}
	if y1 > r.ch {
		y1 = r.ch
	}
	if x1 <= x0 || y1 <= y0 {
		return
	}
	// Optional background color: fill the visible region first, then overlay the mesh.
	if sh.background != nil {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				a := alpha
				if clip != nil {
					m := clip.a[y*clip.w+x]
					if m == 0 {
						continue
					}
					a *= float64(m) / 255
				}
				if pathCov != nil {
					if x < pathCov.x0 || x >= pathCov.x0+pathCov.w || y < pathCov.y0 || y >= pathCov.y0+pathCov.h {
						continue
					}
					m := pathCov.a[(y-pathCov.y0)*pathCov.w+(x-pathCov.x0)]
					if m == 0 {
						continue
					}
					a *= float64(m) / 255
				}
				r.canvas.blend(x, y, *sh.background, a, mode)
			}
		}
	}
	dev := make([]meshVertex, len(sh.mesh.verts))
	for i, v := range sh.mesh.verts {
		dx, dy := shadeToDev.apply(v.x, v.y)
		dev[i] = meshVertex{x: dx, y: dy, c: v.c}
	}
	// Mesh device bounding box, narrowing the scan range further.
	meshMinX, meshMinY := math.Inf(1), math.Inf(1)
	meshMaxX, meshMaxY := math.Inf(-1), math.Inf(-1)
	for _, v := range dev {
		if v.x < meshMinX {
			meshMinX = v.x
		}
		if v.x > meshMaxX {
			meshMaxX = v.x
		}
		if v.y < meshMinY {
			meshMinY = v.y
		}
		if v.y > meshMaxY {
			meshMaxY = v.y
		}
	}
	if ix := int(math.Floor(meshMinX)); ix > x0 {
		x0 = ix
	}
	if iy := int(math.Floor(meshMinY)); iy > y0 {
		y0 = iy
	}
	if ix := int(math.Ceil(meshMaxX)); ix < x1 {
		x1 = ix
	}
	if iy := int(math.Ceil(meshMaxY)); iy < y1 {
		y1 = iy
	}
	if x1 <= x0 || y1 <= y0 {
		return
	}
	const bandH = 128
	bw := x1 - x0
	for bandY := y0; bandY < y1; bandY += bandH {
		bh := bandH
		if bandY+bh > y1 {
			bh = y1 - bandY
		}
		accum := make([]meshAccum, bw*bh)
		for _, tri := range sh.mesh.tris {
			p0, p1, p2 := dev[tri[0]], dev[tri[1]], dev[tri[2]]
			area := (p1.x-p0.x)*(p2.y-p0.y) - (p2.x-p0.x)*(p1.y-p0.y)
			if math.Abs(area) < 1e-9 {
				continue
			}
			tminX := math.Min(p0.x, math.Min(p1.x, p2.x))
			tmaxX := math.Max(p0.x, math.Max(p1.x, p2.x))
			tminY := math.Min(p0.y, math.Min(p1.y, p2.y))
			tmaxY := math.Max(p0.y, math.Max(p1.y, p2.y))
			px0 := int(math.Floor(tminX))
			px1 := int(math.Ceil(tmaxX))
			py0 := int(math.Floor(tminY))
			py1 := int(math.Ceil(tmaxY))
			if px0 < x0 {
				px0 = x0
			}
			if px1 > x1 {
				px1 = x1
			}
			if py0 < bandY {
				py0 = bandY
			}
			if py1 > bandY+bh {
				py1 = bandY + bh
			}
			if px1 <= px0 || py1 <= py0 {
				continue
			}
			invArea := 1 / area
			cr0, cr1, cr2 := float64(p0.c.r), float64(p1.c.r), float64(p2.c.r)
			cg0, cg1, cg2 := float64(p0.c.g), float64(p1.c.g), float64(p2.c.g)
			cb0, cb1, cb2 := float64(p0.c.b), float64(p1.c.b), float64(p2.c.b)
			for y := py0; y < py1; y++ {
				rowBase := (y - bandY) * bw
				for x := px0; x < px1; x++ {
					var sr, sg, sb, sw float64
					for sy := 0.25; sy < 1; sy += 0.5 {
						syf := float64(y) + sy
						dy1 := syf - p0.y
						for sx := 0.25; sx < 1; sx += 0.5 {
							sxf := float64(x) + sx
							dx0 := sxf - p0.x
							// Barycentric weights: w0 for p0, w1 for p1, w2 for p2
							w1 := (dx0*(p2.y-p0.y) - (p2.x-p0.x)*dy1) * invArea
							w2 := ((p1.x-p0.x)*dy1 - dx0*(p1.y-p0.y)) * invArea
							w0 := 1 - w1 - w2
							if w0 < -1e-6 || w1 < -1e-6 || w2 < -1e-6 {
								continue
							}
							if w0 < 0 {
								w0 = 0
							}
							if w1 < 0 {
								w1 = 0
							}
							if w2 < 0 {
								w2 = 0
							}
							sr += w0*cr0 + w1*cr1 + w2*cr2
							sg += w0*cg0 + w1*cg1 + w2*cg2
							sb += w0*cb0 + w1*cb1 + w2*cb2
							sw++
						}
					}
					if sw == 0 {
						continue
					}
					ai := rowBase + (x - x0)
					accum[ai].w += float32(sw * 0.25)
					accum[ai].r += float32(sr * 0.25)
					accum[ai].g += float32(sg * 0.25)
					accum[ai].b += float32(sb * 0.25)
				}
			}
		}
		for y := bandY; y < bandY+bh; y++ {
			rowBase := (y - bandY) * bw
			for x := x0; x < x1; x++ {
				acc := accum[rowBase+(x-x0)]
				if acc.w <= 0 {
					continue
				}
				cov := float64(acc.w)
				if cov > 1 {
					cov = 1
				}
				if pathCov != nil {
					if x < pathCov.x0 || x >= pathCov.x0+pathCov.w || y < pathCov.y0 || y >= pathCov.y0+pathCov.h {
						continue
					}
					m := pathCov.a[(y-pathCov.y0)*pathCov.w+(x-pathCov.x0)]
					if m == 0 {
						continue
					}
					cov *= float64(m) / 255
				}
				if clip != nil {
					m := clip.a[y*clip.w+x]
					if m == 0 {
						continue
					}
					cov *= float64(m) / 255
				}
				if cov <= 0 {
					continue
				}
				inv := 1 / acc.w
				clamp := func(v float32) uint8 {
					if v < 0 {
						return 0
					}
					if v > 255 {
						return 255
					}
					return uint8(v + 0.5)
				}
				col := rgbColor{
					r: clamp(acc.r * inv),
					g: clamp(acc.g * inv),
					b: clamp(acc.b * inv),
				}
				r.canvas.blend(x, y, col, alpha*cov, mode)
			}
		}
	}
}
