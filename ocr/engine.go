package ocr

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/dtypes"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/compute/shapes"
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

// recCacheEntry is a cached per-width recognition Exec with an in-use lease
// count; an entry evicted while leased is finalized by its last release.
type recCacheEntry struct {
	exec    *infer.Exec
	refs    int
	evicted bool
}

// recCacheKey identifies a compiled recognition Exec by pack index and width
// (pack 0 is the single/default recognition model).
type recCacheKey struct {
	model int
	width int
}

// idempotent.
type Engine struct {
	opts  Options
	chars []string

	backend compute.Backend

	// recModel is the active recognition model (multilingual tier loaded in
	// New, or the embedded one loaded lazily), parsed once and reused for the
	// character table and per-width compilation.
	recModel *infer.Model
	// recLangs holds the multilingual recognition packs when RecModelRoot is
	// set; recognition then routes per page with per-line overrides.
	recLangs []recLanguage

	mu          sync.Mutex
	detModel    *infer.Model
	detCache    map[[2]int]*infer.Exec
	recCache    map[recCacheKey]*recCacheEntry
	recOrder    []recCacheKey // rec width buckets, least-recently-used first
	clsModel    *infer.Model
	clsExec     *infer.Exec
	tableModel  *infer.Model
	tableChars  []string
	tableExec   *infer.Exec // full table model (encoder + Loop decode; fixed input width 488, non-488 input is out of model distribution, see ledger)
	layoutModel *infer.Model
	layoutExec  *infer.Exec    // layout detection (external directory, lazily loaded)
	layoutProf  layoutProfile  // active layout contract (manifest beside the weights, or embedded PP-DocLayoutV2 default)
	formula     *formulaEngine // formula recognition (PP-FormulaNet, lazily loaded from external directory)

	// Lifecycle: enter/leave bracket public calls; Close rejects new calls,
	// waits for active ones to drain, then releases resources.
	lifeMu   sync.Mutex
	lifeCond *sync.Cond
	active   int
	closed   bool
	closing  bool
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
		recCache: map[recCacheKey]*recCacheEntry{},
	}
	e.lifeCond = sync.NewCond(&e.lifeMu)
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
	if o.RecModelRoot != "" {
		langs, err := loadRecLanguages(o.RecModelRoot)
		if err != nil {
			e.Close()
			return nil, err
		}
		e.recLangs = langs
	} else if dir := o.recDir(); dir != "" {
		recData, err := readModel(dir, "rec.onnx")
		if err != nil {
			e.Close()
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		m, err := infer.Load(recData)
		if err != nil {
			e.Close()
			return nil, fmt.Errorf("ocr: rec model: %w", err)
		}
		e.recModel = m
		if ch := m.Metadata("character"); ch != "" {
			dict, err := parseDict([]byte(ch))
			if err != nil {
				e.Close()
				return nil, fmt.Errorf("ocr: rec model character table: %w", err)
			}
			e.chars = append([]string{"blank"}, dict...)
			e.chars = append(e.chars, " ")
		}
	}
	if len(e.recLangs) == 0 && len(e.chars) == 0 {
		dictData, err := o.readDict()
		if err != nil {
			e.Close()
			return nil, err
		}
		dict, err := parseDict(dictData)
		if err != nil {
			e.Close()
			return nil, err
		}
		e.chars = append([]string{"blank"}, dict...)
		e.chars = append(e.chars, " ")
	}
	// det model: parsed once, compiled per size in detExec.
	detData, err := readModel(o.ModelDir, "det.onnx")
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("ocr: det model: %w", err)
	}
	if e.detModel, err = infer.Load(detData); err != nil {
		e.Close()
		return nil, fmt.Errorf("ocr: det model: %w", err)
	}
	// cls is fixed 80x160; precompile it
	clsData, err := readModel(o.ModelDir, "cls.onnx")
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	clsModel, err := infer.Load(clsData)
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	e.clsModel = clsModel
	cls, err := clsModel.Compile(b, batchDims(o.ClsBatchSize, pipeline.CLS_H, pipeline.CLS_W))
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("ocr: cls model: %w", err)
	}
	e.clsExec = cls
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
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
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

	// Detection: preprocess directly into a backend input tensor (shared
	// memory on CPU, avoiding intermediate page-sized copies).
	detParams := pipeline.DetPreprocessParams{
		LimitSideLen: e.opts.DetLimitSideLen,
		LimitType:    e.opts.DetLimitType,
		MaxSideLimit: e.opts.DetMaxSideLimit,
		Mean:         e.opts.DetMean,
		Std:          e.opts.DetStd,
	}
	nw, nh, err := pipeline.DetPreprocessSize(im, detParams)
	if err != nil {
		return nil, err
	}
	detT, err := tensors.FromShapeForBackend(e.backend, 0, shapes.Make(dtypes.Float32, 1, nh, nw, 3))
	if err != nil {
		return nil, fmt.Errorf("ocr: det input tensor: %w", err)
	}
	var in *pipeline.DetInput
	var fillErr error
	if err := tensors.MutableFlatData(detT, func(flat []float32) {
		in, fillErr = pipeline.DetPreprocessInto(flat, im, detParams)
	}); err != nil {
		_ = detT.FinalizeAll()
		return nil, fmt.Errorf("ocr: det input tensor: %w", err)
	}
	if fillErr != nil {
		_ = detT.FinalizeAll()
		return nil, fillErr
	}
	det, err := e.detExec([2]int{in.W, in.H})
	if err != nil {
		_ = detT.FinalizeAll()
		return nil, err
	}
	out := det.MustRun(detT)[0]
	_ = detT.FinalizeAll()
	prob, err := flatF32(out)
	if err != nil {
		_ = out.FinalizeAll()
		return nil, err
	}
	if err := pollCtx(ctx); err != nil {
		_ = out.FinalizeAll()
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
	_ = out.FinalizeAll()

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

	angles, err := e.classifyCrops(ctx, crops)
	if err != nil {
		return nil, err
	}
	texts := make([]string, len(crops))
	scores := make([]float64, len(crops))
	if len(e.recLangs) > 0 {
		texts, scores, err = e.recognizeRouted(ctx, crops, angles)
		if err != nil {
			return nil, err
		}
		for i := range texts {
			if scores[i] >= e.opts.RecScoreThresh {
				// RTL scripts (Arabic/Hebrew etc.): the recognition model outputs
				// visual order; reverse the line back to logical order (non-RTL
				// lines are returned unchanged, see rtl.go).
				texts[i] = rtlNormalize(texts[i])
			} else {
				texts[i], scores[i] = "", 0
			}
		}
	} else {
		if angles != nil {
			for i := range crops {
				if angles[i] == 1 {
					crops[i] = imops.Rot180(crops[i])
				}
			}
		}
		// Recognition: plan batches without touching pixels, then materialize, run,
		// decode and release one batch at a time so the page's normalized float
		// inputs are never all live at once.
		for _, group := range pipeline.PlanRecBatches(crops, e.opts.RecBatchSize) {
			if err := pollCtx(ctx); err != nil {
				return nil, err
			}
			batchTexts, batchScores, err := e.runRecBatch(crops, group)
			if err != nil {
				return nil, err
			}
			for k, idx := range group.Indices {
				if batchScores[k] >= e.opts.RecScoreThresh {
					texts[idx] = rtlNormalize(batchTexts[k])
					scores[idx] = batchScores[k]
				}
			}
			for _, i := range group.Indices {
				crops[i] = nil // release the consumed crop for GC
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

// classifyCrops runs text-line orientation classification and returns 0
// (upright) or 1 (180°) per crop without rotating the crops. Returns nil when
// classification is disabled or there are no crops.
func (e *Engine) classifyCrops(ctx context.Context, crops []*imops.Image) ([]int, error) {
	if !e.opts.TextlineOrientation || len(crops) == 0 {
		return nil, nil
	}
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
		_ = inT.FinalizeAll()
		f, err := flatF32(out)
		if err != nil {
			_ = out.FinalizeAll()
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
		_ = out.FinalizeAll()
	}
	return angles, nil
}

// enter registers an in-flight engine call. Once Close starts, new calls are
// rejected with an error and Close waits for active calls to drain.
func (e *Engine) enter() error {
	e.lifeMu.Lock()
	defer e.lifeMu.Unlock()
	if e.closed {
		return errInvalid("engine is closed")
	}
	e.active++
	return nil
}

func (e *Engine) leave() {
	e.lifeMu.Lock()
	e.active--
	if e.active == 0 {
		e.lifeCond.Broadcast()
	}
	e.lifeMu.Unlock()
}

// Close stops accepting new calls, waits for in-flight calls to return, then
// releases the engine compile caches, loaded models (det/rec/cls/table/layout/
// formula exec), and the exclusive inference backend (arena mappings, worker
// scheduler, GPU memory / cuBLAS handles via the upstream compute backend's
// Finalize semantics). Close is goroutine-safe and idempotent; calls made
// after Close return an error.
func (e *Engine) Close() {
	e.lifeMu.Lock()
	if e.closed {
		for e.closing {
			e.lifeCond.Wait()
		}
		e.lifeMu.Unlock()
		return
	}
	e.closed = true
	e.closing = true
	for e.active > 0 {
		e.lifeCond.Wait()
	}
	e.lifeMu.Unlock()
	e.releaseResources()
	e.lifeMu.Lock()
	e.closing = false
	e.lifeCond.Broadcast()
	e.lifeMu.Unlock()
}

func (e *Engine) releaseResources() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.detCache {
		c.Finalize()
	}
	for _, c := range e.recCache {
		c.exec.Finalize()
	}
	if e.clsExec != nil {
		e.clsExec.Finalize()
	}
	e.detCache = map[[2]int]*infer.Exec{}
	e.recCache = map[recCacheKey]*recCacheEntry{}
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
	for _, l := range e.recLangs {
		if l.model != nil {
			l.model.Finalize()
		}
	}
	e.recLangs = nil
	e.detModel, e.clsModel, e.recModel, e.tableModel, e.layoutModel = nil, nil, nil, nil, nil
	if e.backend != nil {
		e.backend.Finalize()
		e.backend = nil
	}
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

// recExecLease acquires the compiled recognition Exec for pack modelIdx and
// width and returns a release function that must be called after the batch
// finishes. Evicted entries that still have in-use leases are finalized by
// their last release, so concurrent eviction cannot finalize an executor
// mid-execution.
func (e *Engine) recExecLease(modelIdx, width int) (*infer.Exec, func(), error) {
	key := recCacheKey{model: modelIdx, width: width}
	e.mu.Lock()
	if entry, ok := e.recCache[key]; ok {
		e.recTouch(key)
		entry.refs++
		exec := entry.exec
		e.mu.Unlock()
		return exec, e.releaseRecExec(entry), nil
	}
	var model *infer.Model
	if len(e.recLangs) > 0 {
		if modelIdx < 0 || modelIdx >= len(e.recLangs) {
			e.mu.Unlock()
			return nil, nil, fmt.Errorf("ocr: rec model index %d out of range", modelIdx)
		}
		model = e.recLangs[modelIdx].model
	} else {
		if modelIdx != 0 {
			e.mu.Unlock()
			return nil, nil, fmt.Errorf("ocr: rec model index %d out of range", modelIdx)
		}
		if e.recModel == nil {
			data, err := readModel(e.opts.ModelDir, "rec.onnx")
			if err != nil {
				e.mu.Unlock()
				return nil, nil, fmt.Errorf("ocr: rec model: %w", err)
			}
			m, err := infer.Load(data)
			if err != nil {
				e.mu.Unlock()
				return nil, nil, fmt.Errorf("ocr: rec model: %w", err)
			}
			e.recModel = m
		}
		model = e.recModel
	}
	c, err := model.Compile(e.backend, []int{e.opts.RecBatchSize, pipeline.REC_H, width, 3})
	if err != nil {
		e.mu.Unlock()
		return nil, nil, fmt.Errorf("ocr: rec model: %w", err)
	}
	entry := &recCacheEntry{exec: c, refs: 1}
	e.recCache[key] = entry
	e.recOrder = append(e.recOrder, key)
	// Each cached Exec retains its weight copies and activation buffers, so an
	// unbounded per-width cache accumulates GBs across dense pages (every new
	// width bucket pins one more instance). Cap it LRU-style: evicted buckets
	// are finalized (buffers released) and recompiled on demand — recognition
	// output is unchanged.
	var toFinalize []*infer.Exec
	for len(e.recCache) > recCacheMax {
		oldest := e.recOrder[0]
		e.recOrder = e.recOrder[1:]
		if cached, ok := e.recCache[oldest]; ok {
			delete(e.recCache, oldest)
			if cached.refs == 0 {
				toFinalize = append(toFinalize, cached.exec)
			} else {
				cached.evicted = true
			}
		}
	}
	e.mu.Unlock()
	for _, ex := range toFinalize {
		ex.Finalize()
	}
	return c, e.releaseRecExec(entry), nil
}

func (e *Engine) releaseRecExec(entry *recCacheEntry) func() {
	return func() {
		e.mu.Lock()
		entry.refs--
		finalize := entry.refs == 0 && entry.evicted
		e.mu.Unlock()
		if finalize {
			entry.exec.Finalize()
		}
	}
}

// recTouch moves a width bucket to the most-recently-used end.
func (e *Engine) recTouch(key recCacheKey) {
	for i, k := range e.recOrder {
		if k == key {
			e.recOrder = append(append(e.recOrder[:i:i], e.recOrder[i+1:]...), key)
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

// recChars returns the character table for pack modelIdx.
func (e *Engine) recChars(modelIdx int) []string {
	if len(e.recLangs) > 0 {
		return e.recLangs[modelIdx].chars
	}
	return e.chars
}

// runRecBatch executes one recognition batch with the default recognition
// model (or the single configured model).
func (e *Engine) runRecBatch(imgs []*imops.Image, group pipeline.RecBatchGroup) ([]string, []float64, error) {
	return e.runRecBatchFor(0, imgs, group)
}

// runRecBatchFor executes one recognition batch with pack modelIdx. It leases
// the pack/width executor (deferred finalization-safe eviction), fills the
// input tensor directly from the crop images (shared backend memory when
// available, no intermediate batch slice), decodes CTC in group.Indices order,
// and finalizes the input and output tensors before returning. Results align
// with group.Indices.
func (e *Engine) runRecBatchFor(modelIdx int, imgs []*imops.Image, group pipeline.RecBatchGroup) ([]string, []float64, error) {
	rec, release, err := e.recExecLease(modelIdx, group.W)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	shape := shapes.Make(dtypes.Float32, len(group.Indices), pipeline.REC_H, group.W, 3)
	inT, err := tensors.FromShapeForBackend(e.backend, 0, shape)
	if err != nil {
		return nil, nil, fmt.Errorf("ocr: rec input tensor: %w", err)
	}
	defer func() { _ = inT.FinalizeAll() }()
	if err := tensors.MutableFlatData(inT, func(flat []float32) {
		pipeline.FillRecBatchData(flat, imgs, group)
	}); err != nil {
		return nil, nil, fmt.Errorf("ocr: rec input tensor: %w", err)
	}
	out := rec.MustRun(inT)[0]
	defer func() { _ = out.FinalizeAll() }()
	f, err := flatF32(out)
	if err != nil {
		return nil, nil, err
	}
	dims := out.Shape().Dimensions
	steps, classes := dims[1], dims[2]
	chars := e.recChars(modelIdx)
	if classes != len(chars) {
		return nil, nil, fmt.Errorf("ocr: rec output class count %d != character table %d (model and dictionary mismatch)", classes, len(chars))
	}
	texts := make([]string, len(group.Indices))
	scores := make([]float64, len(group.Indices))
	for k := range group.Indices {
		text, score := pipeline.CTCDecode(f[k*steps*classes:(k+1)*steps*classes], steps, classes, chars)
		texts[k], scores[k] = text, score
	}
	return texts, scores, nil
}

func flatF32(t *tensors.Tensor) ([]float32, error) {
	var out []float32
	err := t.ConstFlatData(func(flat any) {
		out = flat.([]float32)
	})
	return out, err
}

// finalizeTensors releases an inference call's input or output tensors.
func finalizeTensors(ts ...*tensors.Tensor) {
	for _, t := range ts {
		if t != nil {
			_ = t.FinalizeAll()
		}
	}
}

// RecognizePage implements the root-package owl.OCR interface: recognizes a
// full-page RGB image into reading-order text lines. ctx may be nil; when
// canceled the engine stops between pipeline stages (bound: one in-flight
// inference, typically detection) and returns a context error. Lets callers
// pass an Engine to owl.WithOCR.
func (e *Engine) RecognizePage(ctx context.Context, w, h int, rgb []uint8) ([]owl.OCRLine, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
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
