package ocr

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/infer"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

var (
	errInvalid = func(msg string) error { return fmt.Errorf("ocr: %s", msg) }
)

// Line is one recognized text line (coordinates in source image pixels).
type Line struct {
	Poly  [4][2]float64
	Text  string
	Score float64
}

// Engine is the PP-OCRv6 small three-model inference engine.
//
// Construct once and reuse across documents: model loading and per-shape
// compilation are cached. Safe for concurrent Recognize/RecognizePage calls
// (verified on the default "go" backend under -race with byte-identical
// outputs; lazy loads and the shape caches are mutex-protected) -- peak
// memory grows with the number of in-flight calls. GPU backends (mps/cuda)
// are not validated for concurrent inference. Close is goroutine-safe and
// recCacheMax caps the per-width compiled recognition Execs kept alive (LRU):
// each instance retains weight copies and activation buffers, so a dense
// multi-page run would otherwise pin a GB-scale working set.
const recCacheMax = 8

// idempotent.
type Engine struct {
	opts  Options
	chars []string

	backend compute.Backend

	// recModel is the active recognition model (multilingual tier loaded in
	// New, or the embedded one loaded lazily), parsed once and reused for the
	// character table and per-width compilation.
	recModel *infer.Model

	mu          sync.Mutex
	detModel    *infer.Model
	detCache    map[[2]int]*infer.Exec
	recCache    map[int]*infer.Exec
	recOrder    []int // rec width buckets, least-recently-used first
	clsModel    *infer.Model
	clsExec     *infer.Exec
	tableModel  *infer.Model
	tableChars  []string
	tableExec   *infer.Exec // full table model (encoder + Loop decode; fixed input width 488, non-488 input is out of model distribution, see ledger)
	layoutModel *infer.Model
	layoutExec  *infer.Exec    // layout detection (external directory, lazily loaded)
	layoutProf  layoutProfile  // active layout contract (manifest beside the weights, or embedded PP-DocLayoutV2 default)
	formula     *formulaEngine // formula recognition (PP-FormulaNet, lazily loaded from external directory)
}

// New builds the engine from options and loads models; invalid options return an error.
func New(opts ...Option) (*Engine, error) {
	o := defaultOptions()
	for _, f := range opts {
		f(&o)
	}
	if err := o.validate(); err != nil {
		return nil, err
	}
	e := &Engine{
		opts:     o,
		detCache: map[[2]int]*infer.Exec{},
		recCache: map[int]*infer.Exec{},
	}
	name := backendName(o.Backend)
	if name == "" {
		name = "go"
	}
	var b compute.Backend
	var err error
	if name == "go" {
		var cfg string
		if o.Threads > 0 {
			cfg = fmt.Sprintf("parallelism=%d", o.Threads)
		}
		b, err = gobackendNew(cfg)
	} else {
		b, err = newComputeBackend(o.Backend)
	}
	if err != nil {
		return nil, fmt.Errorf("ocr: inference backend: %w", err)
	}
	e.backend = b
	// Character table: blank + dict lines + space (CTCLabelDecode layout).
	// An external recognition model (multilingual) carries its own character
	// table and takes precedence: users only need to ship the onnx, and
	// model/dict mismatch is avoided; fall back to dict.txt without metadata.
	if dir := o.recDir(); dir != "" {
		recData, err := readModel(dir, "rec.onnx")
		if err != nil {
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		m, err := infer.Load(recData)
		if err != nil {
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		e.recModel = m
		if ch := m.Metadata("character"); ch != "" {
			dict, err := parseDict([]byte(ch))
			if err != nil {
				return nil, fmt.Errorf("ocr: rec model character table: %w", err)
			}
			e.chars = append([]string{"blank"}, dict...)
			e.chars = append(e.chars, " ")
		}
	}
	if len(e.chars) == 0 {
		dictData, err := o.readDict()
		if err != nil {
			return nil, err
		}
		dict, err := parseDict(dictData)
		if err != nil {
			return nil, err
		}
		e.chars = append([]string{"blank"}, dict...)
		e.chars = append(e.chars, " ")
	}
	// det model: parsed once, compiled per size in detExec.
	detData, err := readModel(o.ModelDir, "det.onnx")
	if err != nil {
		return nil, fmt.Errorf("ocr: det model: %w", err)
	}
	if e.detModel, err = infer.Load(detData); err != nil {
		return nil, fmt.Errorf("ocr: det model: %w", err)
	}
	// cls is fixed 80x160; precompile it
	clsData, err := readModel(o.ModelDir, "cls.onnx")
	if err != nil {
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	clsModel, err := infer.Load(clsData)
	if err != nil {
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	cls, err := clsModel.Compile(b, batchDims(o.ClsBatchSize, pipeline.CLS_H, pipeline.CLS_W))
	if err != nil {
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	e.clsModel, e.clsExec = clsModel, cls
	// Construction-time backend smoke: execute one minimal det forward so a
	// backend that cannot run the converted models (e.g. mps rejecting
	// zero-size buffers, see backend_mps.go) fails here, with a clear error,
	// instead of panicking mid-Recognize.
	smoke, err := e.detExec([2]int{32, 32})
	if err == nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("ocr: inference backend %q smoke test: %v", name, r)
				}
			}()
			smoke.MustRun(tensors.FromFlatDataAndDimensions(make([]float32, 32*32*3), 1, 32, 32, 3))
		}()
	}
	if err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// batchDims returns the NHWC input dims the engine feeds for one image input
// with the given batch/height/width and 3 channels.
func batchDims(batch, h, w int) []int { return []int{batch, h, w, 3} }

// Recognize recognizes one image and returns sorted text lines. rgb is 8-bit
// RGB in row-major HxWx3; coordinates share the pixel coordinate system of w/h.
func (e *Engine) Recognize(w, h int, rgb []uint8) ([]Line, error) {
	return e.recognize(nil, w, h, rgb)
}

// pollCtx reports the context error at pipeline-stage boundaries (nil ctx is
// valid). One in-flight inference (typically detection) is uninterruptible:
// that stage is the cancellation-latency bound.
func pollCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// recognize is Recognize with cooperative cancellation: ctx may be nil. The
// deskew, crop and postprocess phases are pure Go; ctx is polled before
// detection and between the classification and recognition batches, so a
// cancel lands within one in-flight inference.
func (e *Engine) recognize(ctx context.Context, w, h int, rgb []uint8) ([]Line, error) {
	if err := pollCtx(ctx); err != nil {
		return nil, err
	}
	im := &imops.Image{W: w, H: h, RGB: rgb}
	// Deskew (WithDeskew): rotate small-angle scanned pages back to horizontal before detection
	if e.opts.Deskew {
		im, _ = imops.Deskew(im)
	}

	// Detection
	in, err := pipeline.DetPreprocess(im)
	if err != nil {
		return nil, err
	}
	det, err := e.detExec([2]int{in.W, in.H})
	if err != nil {
		return nil, err
	}
	inT := tensors.FromFlatDataAndDimensions(in.Data, 1, in.H, in.W, 3)
	out := det.MustRun(inT)[0]
	prob, err := flatF32(out)
	if err != nil {
		return nil, err
	}
	if err := pollCtx(ctx); err != nil {
		return nil, err
	}
	post := pipeline.DetParams{
		Thresh:    e.opts.DetThresh,
		BoxThresh: e.opts.DetBoxThresh,
		Unclip:    e.opts.DetUnclipRatio,
		MaxCand:   e.opts.DetMaxCandidates,
		Dilate:    e.opts.DetDilate,
	}
	polys := post.DetPostprocess(prob, in.W, in.H, in.SrcW, in.SrcH)

	// Cropping
	var crops []*imops.Image
	var keep [][4][2]float64
	for _, poly := range polys {
		var pts [][2]float64
		for i := 0; i < 4; i++ {
			pts = append(pts, [2]float64{poly[i][0], poly[i][1]})
		}
		c := pipeline.CropLine(im, pts)
		if c == nil || c.W <= 0 || c.H <= 0 {
			continue
		}
		crops = append(crops, c)
		keep = append(keep, poly)
	}

	// Orientation classification
	if e.opts.TextlineOrientation && len(crops) > 0 {
		angles := make([]int, 0, len(crops))
		bs := e.opts.ClsBatchSize
		for s := 0; s < len(crops); s += bs {
			if err := pollCtx(ctx); err != nil {
				return nil, err
			}
			t := s + bs
			if t > len(crops) {
				t = len(crops)
			}
			data := pipeline.ClsPreprocess(crops[s:t])
			inT := tensors.FromFlatDataAndDimensions(data, t-s, pipeline.CLS_H, pipeline.CLS_W, 3)
			out := e.clsExec.MustRun(inT)[0]
			f, err := flatF32(out)
			if err != nil {
				return nil, err
			}
			n := t - s
			steps := len(f) / n
			for k := 0; k < n; k++ {
				best, bi := float32(-1), 0
				for c2 := 0; c2 < 2; c2++ {
					if v := f[k*steps+c2]; v > best {
						best, bi = v, c2
					}
				}
				angles = append(angles, bi)
			}
		}
		for i := range crops {
			if angles[i] == 1 {
				crops[i] = imops.Rot180(crops[i])
			}
		}
	}

	// Recognition
	batches := pipeline.RecBatch(crops, e.opts.RecBatchSize)
	texts := make([]string, len(crops))
	scores := make([]float64, len(crops))
	for _, batch := range batches {
		if err := pollCtx(ctx); err != nil {
			return nil, err
		}
		rec, err := e.recExec(batch[0].W)
		if err != nil {
			return nil, err
		}
		data := make([]float32, 0, len(batch)*pipeline.REC_H*batch[0].W*3)
		for _, it := range batch {
			data = append(data, it.Data...)
		}
		inT := tensors.FromFlatDataAndDimensions(data, len(batch), pipeline.REC_H, batch[0].W, 3)
		out := rec.MustRun(inT)[0]
		f, err := flatF32(out)
		if err != nil {
			return nil, err
		}
		shape := out.Shape().Dimensions
		steps, classes := shape[1], shape[2]
		if classes != len(e.chars) {
			return nil, fmt.Errorf("ocr: rec output class count %d != character table %d (model and dictionary mismatch)", classes, len(e.chars))
		}
		for k, it := range batch {
			text, score := pipeline.CTCDecode(f[k*steps*classes:(k+1)*steps*classes], steps, classes, e.chars)
			if score >= e.opts.RecScoreThresh {
				// RTL scripts (Arabic/Hebrew etc.): the recognition model outputs
				// visual order; reverse the line back to logical order (non-RTL
				// lines are returned unchanged, see rtl.go).
				texts[it.Index] = rtlNormalize(text)
				scores[it.Index] = score
			}
		}
	}

	lines := make([]Line, 0, len(keep))
	for i, poly := range keep {
		if texts[i] == "" && scores[i] == 0 {
			continue
		}
		lines = append(lines, Line{Poly: poly, Text: texts[i], Score: scores[i]})
	}
	return lines, nil
}

// Close releases the engine compile caches and loaded models (det/rec/cls/
// table/layout/formula exec). GPU backend (mps/cuda) memory, cuBLAS handles
// and driver resources are released within the upstream compute backend's
// Finalize semantics (goroutine-safe, idempotent, no error return), so Close
// returns no error.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.detCache {
		c.Finalize()
	}
	for _, c := range e.recCache {
		c.Finalize()
	}
	if e.clsExec != nil {
		e.clsExec.Finalize()
	}
	e.detCache = map[[2]int]*infer.Exec{}
	e.recCache = map[int]*infer.Exec{}
	e.recOrder = nil
	e.clsExec = nil
	e.closeTable()
	e.closeLayout()
	e.closeFormula()
	for _, m := range []*infer.Model{e.detModel, e.clsModel, e.recModel, e.tableModel, e.layoutModel} {
		if m != nil {
			m.Finalize()
		}
	}
	e.detModel, e.clsModel, e.recModel, e.tableModel, e.layoutModel = nil, nil, nil, nil, nil
}

func (e *Engine) detExec(size [2]int) (*infer.Exec, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c, ok := e.detCache[size]; ok {
		return c, nil
	}
	c, err := e.detModel.Compile(e.backend, []int{1, size[1], size[0], 3})
	if err != nil {
		return nil, fmt.Errorf("ocr: det model: %w", err)
	}
	e.detCache[size] = c
	return c, nil
}

func (e *Engine) recExec(width int) (*infer.Exec, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c, ok := e.recCache[width]; ok {
		e.recTouch(width)
		return c, nil
	}
	if e.recModel == nil {
		data, err := readModel(e.opts.ModelDir, "rec.onnx")
		if err != nil {
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		m, err := infer.Load(data)
		if err != nil {
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		e.recModel = m
	}
	c, err := e.recModel.Compile(e.backend, []int{e.opts.RecBatchSize, pipeline.REC_H, width, 3})
	if err != nil {
		return nil, fmt.Errorf("ocr: rec model: %w", err)
	}
	e.recCache[width] = c
	e.recOrder = append(e.recOrder, width)
	// Each cached Exec retains its weight copies and activation buffers, so an
	// unbounded per-width cache accumulates GBs across dense pages (every new
	// width bucket pins one more instance). Cap it LRU-style: evicted buckets
	// are finalized (buffers released) and recompiled on demand — recognition
	// output is unchanged.
	for len(e.recCache) > recCacheMax {
		oldest := e.recOrder[0]
		e.recOrder = e.recOrder[1:]
		if cached, ok := e.recCache[oldest]; ok {
			cached.Finalize()
			delete(e.recCache, oldest)
		}
	}
	return c, nil
}

// recTouch moves a width bucket to the most-recently-used end.
func (e *Engine) recTouch(width int) {
	for i, w := range e.recOrder {
		if w == width {
			e.recOrder = append(append(e.recOrder[:i:i], e.recOrder[i+1:]...), width)
			return
		}
	}
}

// backendName returns the backend registration name (without the ":config" part).
func backendName(s string) string {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return s[:i]
	}
	return s
}

// newComputeBackend builds a compute backend from its registration name.
// compute.NewWithConfig panics when the backend is unregistered (e.g. mps not
// imported on linux); convert that to an error since the backend name comes
// from the caller and a config mistake must not crash the process.
func newComputeBackend(config string) (b compute.Backend, err error) {
	defer func() {
		if r := recover(); r != nil {
			b = nil
			err = fmt.Errorf("ocr: inference backend %q: %v", config, r)
		}
	}()
	return compute.NewWithConfig(config)
}

func parseDict(data []byte) ([]string, error) {
	var chars []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line != "" {
			chars = append(chars, line)
		}
	}
	return chars, sc.Err()
}

func flatF32(t *tensors.Tensor) ([]float32, error) {
	var out []float32
	err := t.ConstFlatData(func(flat any) {
		out = flat.([]float32)
	})
	return out, err
}

// RecognizePage implements the root-package owl.OCR interface: recognizes a
// full-page RGB image into reading-order text lines. ctx may be nil; when
// canceled the engine stops between pipeline stages (bound: one in-flight
// inference, typically detection) and returns a context error. Lets callers
// pass an Engine to owl.WithOCR.
func (e *Engine) RecognizePage(ctx context.Context, w, h int, rgb []uint8) ([]owl.OCRLine, error) {
	lines, err := e.recognize(ctx, w, h, rgb)
	if err != nil {
		return nil, err
	}
	out := make([]owl.OCRLine, len(lines))
	for i, ln := range lines {
		out[i] = owl.OCRLine{Poly: ln.Poly, Text: ln.Text}
	}
	return out, nil
}

// gobackendNew builds the pure-Go inference backend (separate var so tests can stub it).
var gobackendNew = func(cfg string) (compute.Backend, error) {
	return gobackend.New(cfg)
}
