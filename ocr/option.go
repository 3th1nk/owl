// Package ocr provides a pure-Go OCR engine (PP-OCRv6 small three-model set,
// gomlx inference), the library's only public subpackage: it carries heavy
// dependencies, so import it only when the caller needs to process scans.
//
// Engine construction and parameters follow the functional-option style,
// matching root-package owl.With*; defaults are PaddleOCR official defaults,
// and invalid values return an error from New.
package ocr

// Options is the internal carrier for engine options.
type Options struct {
	ModelDir string

	// RecModelDir is the recognition model directory (containing rec.onnx), for
	// multilingual recognition and preferred over ModelDir's rec.onnx;
	// detection and orientation classification reuse the embedded weights
	// (language-agnostic). Multilingual models carry their own character table
	// (ONNX "character" metadata); dict.txt in the directory is used only when
	// the model has no metadata.
	RecModelDir string

	// RecModelRoot is a directory whose immediate subdirectories each contain a
	// recognition model (rec.onnx) for one script/language pack. When set, the
	// engine routes each page to the best-matching pack by script fit and
	// overrides individual lines that fit another pack; mutually exclusive with
	// RecModelDir.
	RecModelRoot string

	// LayoutModelDir is the directory containing the layout model (official
	// PP-DocLayoutV2 ONNX, 204MB, not embedded), file name layout.onnx. When
	// set, the engine implements owl.LayoutEngine.
	LayoutModelDir string

	// FormulaModelDir is the directory containing the formula recognition model
	// (PP-FormulaNet_plus-M ONNX, 591MB, not embedded), file names formula.onnx
	// and tokenizer.json. When set, the engine implements owl.FormulaEngine.
	FormulaModelDir string

	TextlineOrientation bool

	// Deskew enables small-angle skew correction for scanned pages (projection
	// method: detects within +/-5 degrees, rotates only when skew >= 0.3
	// degrees). Off by default -- the official PaddleOCR pipeline does not
	// deskew whole pages; enabling it is a quality enhancement (more stable det
	// line boxes on skewed scans) with zero benefit on straight scans and the
	// cost of a full-page rotation.
	Deskew bool

	DetLimitSideLen  int
	DetLimitType     string // "min" | "max"
	DetMaxSideLimit  int
	DetThresh        float64
	DetBoxThresh     float64
	DetUnclipRatio   float64
	DetMaxCandidates int
	DetDilate        bool
	DetMean          [3]float64
	DetStd           [3]float64

	RecScoreThresh float64
	RecBatchSize   int
	ClsBatchSize   int

	// TableSideLen is the input side-length cap for table structure
	// recognition (official default 488; narrow tall tables improve with higher
	// input, at the cost of slower encoder forward and compilation).
	TableSideLen int

	Threads int
	Backend string
}

func defaultOptions() Options {
	return Options{
		TextlineOrientation: true,
		DetLimitSideLen:     64,
		DetLimitType:        "min",
		DetMaxSideLimit:     4000,
		DetThresh:           0.3,
		DetBoxThresh:        0.6,
		DetUnclipRatio:      1.5,
		DetMaxCandidates:    3000,
		DetMean:             [3]float64{0.485, 0.456, 0.406},
		DetStd:              [3]float64{0.229, 0.224, 0.225},
		RecScoreThresh:      0.0,
		RecBatchSize:        6,
		ClsBatchSize:        6,
	}
}

// Option is an engine construction option.
type Option func(*Options)

// WithLayoutModelDir sets the layout model directory (containing layout.onnx).
// Once set, the engine (via RecognizePage) can be injected into the parse
// pipeline through owl.WithLayout.
func WithLayoutModelDir(dir string) Option {
	return func(o *Options) { o.LayoutModelDir = dir }
}

// WithFormulaModelDir sets the formula recognition model directory (containing
// formula.onnx and tokenizer.json; sources and SHA-256 in docs/models.md). When
// set, the engine implements owl.FormulaEngine, and display_formula regions
// detected by layout can be recognized through it.
func WithFormulaModelDir(dir string) Option {
	return func(o *Options) { o.FormulaModelDir = dir }
}

// WithModelDir sets an external model directory (containing
// det.onnx/rec.onnx/cls.onnx/dict.txt) to load other tiers; the default is the
// embedded small three-model set.
func WithModelDir(dir string) Option {
	return func(o *Options) { o.ModelDir = dir }
}

// WithRecModelDir sets the recognition model directory (containing rec.onnx)
// for multilingual recognition: the embedded dictionary covers only Chinese,
// English and a few symbols (measured zero hits for Hangul/Cyrillic/Arabic/
// Thai/Devanagari); swapping in a multilingual recognition model covers them.
// The model in the directory carries its own character table (ONNX "character"
// metadata), so no separate dict.txt is needed; detection and orientation
// classification reuse embedded weights (language-agnostic).
// Takes precedence over WithModelDir's rec.onnx.
func WithRecModelDir(dir string) Option {
	return func(o *Options) { o.RecModelDir = dir }
}

// WithRecModelRoot sets a root directory of multilingual recognition packs:
// each immediate subdirectory containing rec.onnx is one script/language pack
// (for example arabic/, cyrillic/, korean/, latin/, thai/). The engine picks a
// per-page pack by overall script fit and overrides individual lines whose
// result fits another pack better; detection and orientation classification
// still use the det/cls weights from ModelDir (or embedded). Mutually exclusive
// with WithRecModelDir.
func WithRecModelRoot(dir string) Option {
	return func(o *Options) { o.RecModelRoot = dir }
}

// WithTextlineOrientation toggles text-line orientation classification (official use_textline_orientation).
func WithTextlineOrientation(v bool) Option {
	return func(o *Options) { o.TextlineOrientation = v }
}

// WithDeskew toggles small-angle skew correction for scanned pages (projection method).
func WithDeskew(v bool) Option {
	return func(o *Options) { o.Deskew = v }
}

// WithDetLimitSideLen sets the reference side length for detection resizing (official text_det_limit_side_len).
func WithDetLimitSideLen(n int) Option {
	return func(o *Options) { o.DetLimitSideLen = n }
}

// WithDetLimitType sets the detection resize reference type: min or max (official text_det_limit_type).
func WithDetLimitType(t string) Option {
	return func(o *Options) { o.DetLimitType = t }
}

// WithDetMaxSideLimit sets the upper bound on the long side after resizing (PaddleX module-level max_side_limit).
func WithDetMaxSideLimit(n int) Option {
	return func(o *Options) { o.DetMaxSideLimit = n }
}

// WithDetThresh sets the binarization threshold (official text_det_thresh).
func WithDetThresh(v float64) Option {
	return func(o *Options) { o.DetThresh = v }
}

// WithDetBoxThresh sets the in-box mean filter threshold (official text_det_box_thresh).
func WithDetBoxThresh(v float64) Option {
	return func(o *Options) { o.DetBoxThresh = v }
}

// WithDetUnclipRatio sets the unclip ratio (official text_det_unclip_ratio).
func WithDetUnclipRatio(v float64) Option {
	return func(o *Options) { o.DetUnclipRatio = v }
}

// WithDetMaxCandidates sets the candidate contour cap (model-level config).
func WithDetMaxCandidates(n int) Option {
	return func(o *Options) { o.DetMaxCandidates = n }
}

// WithDetDilate toggles binary image dilation (official dilated, default false).
func WithDetDilate(v bool) Option {
	return func(o *Options) { o.DetDilate = v }
}

// WithDetNormalize overrides detection normalization mean and std (RGB order, official NormalizeImage).
func WithDetNormalize(mean, std [3]float64) Option {
	return func(o *Options) { o.DetMean, o.DetStd = mean, std }
}

// WithRecScoreThresh sets the recognition score filter threshold (official text_rec_score_thresh).
func WithRecScoreThresh(v float64) Option {
	return func(o *Options) { o.RecScoreThresh = v }
}

// WithRecBatchSize sets the recognition batch size (official text_recognition_batch_size).
func WithRecBatchSize(n int) Option {
	return func(o *Options) { o.RecBatchSize = n }
}

// WithClsBatchSize sets the orientation classification batch size (official textline_orientation_batch_size).
func WithClsBatchSize(n int) Option {
	return func(o *Options) { o.ClsBatchSize = n }
}

// WithThreads limits the number of inference threads (official cpu_threads;
// 0 means unlimited, sized to physical cores). Effective only for the go backend.
func WithThreads(n int) Option {
	return func(o *Options) { o.Threads = n }
}

// WithBackend selects the inference backend (compute registration name,
// optionally with ":config"; default "go", the gobackend CPU path). "mps" is
// the optional GPU backend on darwin (Apple MPSGraph/Metal, via
// gomlx/go-darwinml); "cuda" is the optional GPU backend on Linux (amd64/arm64)
// and Windows (amd64) (pure Go, via gomlx/compute-cuda). Any other unregistered
// backend fails at construction.
//
// This option covers only one axis: the execution backend of the same engine;
// any compute registration name may be passed. Replacing the OCR scheme (VLM
// etc.) uses the root-package owl.OCR interface and each engine's own
// constructor, not this option.
func WithBackend(name string) Option {
	return func(o *Options) { o.Backend = name }
}

func (o *Options) validate() error {
	if o.RecModelRoot != "" && o.RecModelDir != "" {
		return errInvalid("RecModelRoot and RecModelDir are mutually exclusive")
	}
	if o.DetLimitSideLen <= 0 {
		return errInvalid("DetLimitSideLen must be positive")
	}
	if o.DetLimitType != "min" && o.DetLimitType != "max" {
		return errInvalid(`DetLimitType must be "min" or "max"`)
	}
	if o.DetMaxSideLimit <= 0 {
		return errInvalid("DetMaxSideLimit must be positive")
	}
	if o.DetThresh <= 0 || o.DetThresh >= 1 {
		return errInvalid("DetThresh must be in (0,1)")
	}
	if o.DetBoxThresh <= 0 || o.DetBoxThresh >= 1 {
		return errInvalid("DetBoxThresh must be in (0,1)")
	}
	if o.DetUnclipRatio <= 0 {
		return errInvalid("DetUnclipRatio must be positive")
	}
	if o.DetMaxCandidates <= 0 {
		return errInvalid("DetMaxCandidates must be positive")
	}
	for _, s := range o.DetStd {
		if s == 0 {
			return errInvalid("DetStd entries must be non-zero")
		}
	}
	if o.RecScoreThresh < 0 || o.RecScoreThresh >= 1 {
		return errInvalid("RecScoreThresh must be in [0,1)")
	}
	if o.RecBatchSize <= 0 {
		return errInvalid("RecBatchSize must be positive")
	}
	if o.ClsBatchSize <= 0 {
		return errInvalid("ClsBatchSize must be positive")
	}
	if o.Threads < 0 {
		return errInvalid("Threads must not be negative")
	}
	return nil
}
