// Package onnx 提供轻量的 ONNX 模型读取：直接解析 protobuf，
// 取图结构（节点、属性、输入输出形状）与权重张量，供建图器按已知模型建前向图。
//
// 不是通用 ONNX 运行时：不做算子语义校验；子图（属性 g，Loop/If 循环体）
// 仅解析供权重与结构探测，静态建图不支持子图执行。
// 设计见 docs/design.md 8.2。
package onnx

import "math"

// ONNX 张量元素类型编号（onnx.TensorProto.DataType 子集，OCR 模型用到与常见者）。
const (
	Float    = 1
	Uint8    = 2
	Int8     = 3
	Uint16   = 4
	Int16    = 5
	Int32    = 6
	Int64    = 7
	String   = 8
	Bool     = 9
	Float16  = 10
	Double   = 11
	Uint32   = 12
	Uint64   = 13
	BFloat16 = 16
)

// OperatorSet 为 opset_import 的一项。
type OperatorSet struct {
	Domain  string
	Version int64
}

// Model 为解析后的 ONNX 模型。
type Model struct {
	IRVersion int64
	Opsets    []OperatorSet
	Producer  string
	Metadata  map[string]string // metadata_props（Paddle 导出在此携带识别词表）
	Graph     *Graph
}

// Opset 返回指定 domain（"" 为主域）的 opset 版本；未声明返回 0。
func (m *Model) Opset(domain string) int64 {
	for _, os := range m.Opsets {
		if os.Domain == domain {
			return os.Version
		}
	}
	return 0
}

// Graph 为计算图。
type Graph struct {
	Name         string
	Nodes        []*Node
	Inputs       []ValueInfo
	Outputs      []ValueInfo
	ValueInfos   []ValueInfo // 中间张量的形状声明，可缺省
	Initializers []*Tensor
}

// CollectConstants 把子图的 Constant 节点拉平为 initializer（decoder 手写
// 解码提取子图常量链用）。
func (g *Graph) CollectConstants() { g.collectConstants() }

// Initializer 按名取权重张量；不存在返回 nil。
func (g *Graph) Initializer(name string) *Tensor {
	for _, t := range g.Initializers {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// collectConstants 把 Constant 节点承载的张量拉平为 initializer 并从图中
// 删除节点。Paddle 导出的模型权重全部以 Constant 节点出现（initializer 为
// 空），建图器按 initializer 统一取参，故在此归一。
func (g *Graph) collectConstants() {
	var kept []*Node
	for _, n := range g.Nodes {
		if n.OpType != "Constant" {
			kept = append(kept, n)
			continue
		}
		if a := n.Attr("value"); a != nil && a.Kind == KindTensor && a.T != nil {
			t := *a.T
			t.Name = n.Outputs[0]
			g.Initializers = append(g.Initializers, &t)
		}
	}
	g.Nodes = kept
}

// Node 为图上单个算子节点。
type Node struct {
	Name    string
	OpType  string
	Domain  string
	Inputs  []string
	Outputs []string
	Attrs   []Attribute
}

// Attr 按名取属性；不存在返回 nil。
func (n *Node) Attr(name string) *Attribute {
	for i := range n.Attrs {
		if n.Attrs[i].Name == name {
			return &n.Attrs[i]
		}
	}
	return nil
}

// Attribute 的值类别。
type AttrKind int

const (
	KindInt AttrKind = iota
	KindFloat
	KindString
	KindTensor
	KindInts
	KindFloats
	KindStrings
	KindGraph
)

// Attribute 为节点属性。值按出现的字段收集（ONNX 属性是 oneof，通常只有一个）。
type Attribute struct {
	Name    string
	Kind    AttrKind
	I       int64
	F       float32
	S       string
	T       *Tensor
	Ints    []int64
	Floats  []float32
	Strings []string
	G       *Graph // g 属性（子图：Loop/If 的循环体）
}

// Tensor 为权重或常量张量。Raw 对解析缓冲的切片引用，持锁者不得释放底层缓冲；
// packed 字段（FloatData 等）与 Raw 互斥，具体形态取决于生成方。
type Tensor struct {
	Name     string
	Dims     []int64
	DataType int32

	Raw       []byte // raw_data
	FloatData []float32
	Int64Data []int64
	Int32Data []int32

	External  bool   // data_location = EXTERNAL
	ExtPath   string // external_data 的 location
	ExtOffset int64
	ExtLength int64
}

// NumElements 返回元素总数；dims 为空（标量）计 1。
func (t *Tensor) NumElements() int64 {
	n := int64(1)
	for _, d := range t.Dims {
		n *= d
	}
	return n
}

// Dim 为形状的一维：固定值或符号名（动态维）。
type Dim struct {
	Value int64
	Param string // 非空表示符号维
}

// ValueInfo 为图的输入/输出/中间张量声明。
type ValueInfo struct {
	Name     string
	ElemType int32
	Shape    []Dim
}

// Floats 以 []float32 返回张量内容：优先 raw_data，否则 packed float_data。
func (t *Tensor) Floats() []float32 {
	if t.Raw != nil {
		n := len(t.Raw) / 4
		out := make([]float32, n)
		for i := 0; i < n; i++ {
			out[i] = f32le(t.Raw[4*i:])
		}
		return out
	}
	return t.FloatData
}

// Int64s 以 []int64 返回张量内容。
func (t *Tensor) Int64s() []int64 {
	if t.Raw != nil {
		n := len(t.Raw) / 8
		out := make([]int64, n)
		for i := 0; i < n; i++ {
			out[i] = int64(u64le(t.Raw[8*i:]))
		}
		return out
	}
	return t.Int64Data
}

// Int32s 以 []int32 返回张量内容。
func (t *Tensor) Int32s() []int32 {
	if t.Raw != nil {
		n := len(t.Raw) / 4
		out := make([]int32, n)
		for i := 0; i < n; i++ {
			out[i] = int32(u32le(t.Raw[4*i:]))
		}
		return out
	}
	return t.Int32Data
}

// Bools 以 []bool 返回张量内容（raw_data 每元素 1 字节，或 int64_data 非零）。
func (t *Tensor) Bools() []bool {
	if t.Raw != nil {
		out := make([]bool, len(t.Raw))
		for i, b := range t.Raw {
			out[i] = b != 0
		}
		return out
	}
	v := t.Int64Data
	out := make([]bool, len(v))
	for i, x := range v {
		out[i] = x != 0
	}
	return out
}

func f32le(b []byte) float32 {
	return math.Float32frombits(u32le(b))
}

func u32le(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func u64le(b []byte) uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		v |= uint64(b[i]) << (8 * i)
	}
	return v
}
