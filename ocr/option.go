// Package ocr 提供纯 Go 的 OCR 引擎(PP-OCRv6 small 三件套,gomlx 推理),
// 是本库唯一的公开子包:依赖重,仅在业务方需要处理扫描件时引入。
//
// 设计方案见 docs/design.md 第八章。引擎构造与参数遵循 O8:函数式选项与根包
// owl.With* 同风格,缺省值取 PaddleOCR 官方缺省,非法值在 New 时返回错误。
package ocr

// Options 为引擎选项的内部载体。
type Options struct {
	ModelDir string

	// RecModelDir 为识别模型目录（含 rec.onnx）：多语种识别专用，优先于
	// ModelDir 的 rec.onnx；检测与方向分类沿用内嵌权重（语言无关）。
	// 多语种模型自带字符表（ONNX 的 character 元数据），目录内 dict.txt
	// 仅在模型无元数据时使用。
	RecModelDir string

	// LayoutModelDir 为版面模型（PP-DocLayoutV2 官方 ONNX，204MB 不内嵌）
	// 所在目录，文件名 layout.onnx。设置后引擎实现 owl.LayoutEngine。
	LayoutModelDir string

	// FormulaModelDir 为公式识别模型（PP-FormulaNet_plus-M ONNX，591MB 不内嵌）
	// 所在目录，文件名 formula.onnx 与 tokenizer.json。设置后引擎实现
	// owl.FormulaEngine。
	FormulaModelDir string

	TextlineOrientation bool

	// Deskew 开关扫描页小角度倾斜矫正（投影法，±5° 内检测、达 0.3°
	// 才旋转）。缺省关——PaddleOCR 官方管线不做整页 deskew，开启属
	// 质量增强（斜扫描件 det 行框更稳），对平直扫描页零收益还付一次
	// 全图旋转的成本。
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

	// TableSideLen 为表格结构识别的输入上限边长(官方缺省 488;窄长
	// 表格在更高输入下结构识别改善,代价为 encoder 前向与编译变慢)。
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

// Option 为引擎构造选项。
type Option func(*Options)

// WithLayoutModelDir 指定版面模型目录(含 layout.onnx)。设置后 RecognizePage
// 所在引擎可经 owl.WithLayout 注入解析流程。
func WithLayoutModelDir(dir string) Option {
	return func(o *Options) { o.LayoutModelDir = dir }
}

// WithFormulaModelDir 指定公式识别模型目录(含 formula.onnx 与 tokenizer.json,
// 来源与 SHA-256 见 docs/models.md)。设置后引擎实现 owl.FormulaEngine,
// 版面检出的 display_formula 区域可交其识别。
func WithFormulaModelDir(dir string) Option {
	return func(o *Options) { o.FormulaModelDir = dir }
}

// WithModelDir 指定外部模型目录(含 det.onnx/rec.onnx/cls.onnx/dict.txt),
// 加载其它档位;缺省用内嵌 small 三件套。
func WithModelDir(dir string) Option {
	return func(o *Options) { o.ModelDir = dir }
}

// WithRecModelDir 指定识别模型目录(含 rec.onnx),用于多语种识别:
// 内嵌字典只覆盖中英文与少量符号(实测谚文/西里尔/阿拉伯/泰文/天城文均为 0),
// 换多语种识别模型即可覆盖。目录内模型自带字符表(ONNX 的 character 元数据),
// 无需另备 dict.txt;检测与方向分类沿用内嵌权重(语言无关)。
// 优先级高于 WithModelDir 的 rec.onnx。
func WithRecModelDir(dir string) Option {
	return func(o *Options) { o.RecModelDir = dir }
}

// WithTextlineOrientation 开关文本行方向分类(官方 use_textline_orientation)。
func WithTextlineOrientation(v bool) Option {
	return func(o *Options) { o.TextlineOrientation = v }
}

// WithDeskew 开关扫描页小角度倾斜矫正（投影法）。
func WithDeskew(v bool) Option {
	return func(o *Options) { o.Deskew = v }
}

// WithDetLimitSideLen 设置检测缩放的基准边(官方 text_det_limit_side_len)。
func WithDetLimitSideLen(n int) Option {
	return func(o *Options) { o.DetLimitSideLen = n }
}

// WithDetLimitType 设置检测缩放基准类型:min 或 max(官方 text_det_limit_type)。
func WithDetLimitType(t string) Option {
	return func(o *Options) { o.DetLimitType = t }
}

// WithDetMaxSideLimit 设置缩放后长边上限(PaddleX 模块级 max_side_limit)。
func WithDetMaxSideLimit(n int) Option {
	return func(o *Options) { o.DetMaxSideLimit = n }
}

// WithDetThresh 设置二值化阈值(官方 text_det_thresh)。
func WithDetThresh(v float64) Option {
	return func(o *Options) { o.DetThresh = v }
}

// WithDetBoxThresh 设置框内均值过滤阈值(官方 text_det_box_thresh)。
func WithDetBoxThresh(v float64) Option {
	return func(o *Options) { o.DetBoxThresh = v }
}

// WithDetUnclipRatio 设置外扩比例(官方 text_det_unclip_ratio)。
func WithDetUnclipRatio(v float64) Option {
	return func(o *Options) { o.DetUnclipRatio = v }
}

// WithDetMaxCandidates 设置候选轮廓上限(模型级配置)。
func WithDetMaxCandidates(n int) Option {
	return func(o *Options) { o.DetMaxCandidates = n }
}

// WithDetDilate 开关二值图膨胀(官方 dilated,缺省 false)。
func WithDetDilate(v bool) Option {
	return func(o *Options) { o.DetDilate = v }
}

// WithDetNormalize 覆盖检测归一化均值与方差(RGB 序,官方 NormalizeImage)。
func WithDetNormalize(mean, std [3]float64) Option {
	return func(o *Options) { o.DetMean, o.DetStd = mean, std }
}

// WithRecScoreThresh 设置识别分数过滤阈值(官方 text_rec_score_thresh)。
func WithRecScoreThresh(v float64) Option {
	return func(o *Options) { o.RecScoreThresh = v }
}

// WithRecBatchSize 设置识别批大小(官方 text_recognition_batch_size)。
func WithRecBatchSize(n int) Option {
	return func(o *Options) { o.RecBatchSize = n }
}

// WithClsBatchSize 设置方向分类批大小(官方 textline_orientation_batch_size)。
func WithClsBatchSize(n int) Option {
	return func(o *Options) { o.ClsBatchSize = n }
}

// WithThreads 限制推理线程数(官方 cpu_threads;0 表示不限,按物理核数)。
// 仅对 go 后端生效。
func WithThreads(n int) Option {
	return func(o *Options) { o.Threads = n }
}

// WithBackend 选择推理后端(compute 注册名,可带 ":config";缺省 "go" 即
// gobackend CPU 路径)。"mps" 为 darwin 上的可选 GPU 后端(Apple
// MPSGraph/Metal,经 gomlx/go-darwinml);"cuda" 为 Linux(amd64/arm64)/
// Windows(amd64)上的可选 GPU 后端(纯 Go,经 gomlx/compute-cuda)。环境
// 要求与配置见 docs/design.md 8.3。其余后端未注册时构造报错。
//
// 本选项只通"同一引擎的执行后端"这一根轴:任何 compute 注册名均可传。
// 不同 OCR 方案(VLM 等)的替换接入点是根包 owl.OCR 接口与各引擎自己的
// 构造器,不经此选项。
func WithBackend(name string) Option {
	return func(o *Options) { o.Backend = name }
}

func (o *Options) validate() error {
	if o.DetLimitSideLen <= 0 {
		return errInvalid("DetLimitSideLen 必须为正")
	}
	if o.DetLimitType != "min" && o.DetLimitType != "max" {
		return errInvalid(`DetLimitType 只接受 "min" 或 "max"`)
	}
	if o.DetMaxSideLimit <= 0 {
		return errInvalid("DetMaxSideLimit 必须为正")
	}
	if o.DetThresh <= 0 || o.DetThresh >= 1 {
		return errInvalid("DetThresh 须在 (0,1) 内")
	}
	if o.DetBoxThresh <= 0 || o.DetBoxThresh >= 1 {
		return errInvalid("DetBoxThresh 须在 (0,1) 内")
	}
	if o.DetUnclipRatio <= 0 {
		return errInvalid("DetUnclipRatio 必须为正")
	}
	if o.DetMaxCandidates <= 0 {
		return errInvalid("DetMaxCandidates 必须为正")
	}
	if o.RecScoreThresh < 0 || o.RecScoreThresh >= 1 {
		return errInvalid("RecScoreThresh 须在 [0,1) 内")
	}
	if o.RecBatchSize <= 0 {
		return errInvalid("RecBatchSize 必须为正")
	}
	if o.ClsBatchSize <= 0 {
		return errInvalid("ClsBatchSize 必须为正")
	}
	if o.Threads < 0 {
		return errInvalid("Threads 不能为负")
	}
	return nil
}
