// Package onnx provides a lightweight ONNX model reader: it parses protobuf
// directly to extract the graph structure (nodes, attributes, input/output
// shapes) and weight tensors, so the graph builder can build a forward graph
// for known models.
//
// It is not a general ONNX runtime: no operator semantic validation; subgraphs
// (attribute g, Loop/If bodies) are only parsed for weight/structure inspection,
// and static graph building does not support subgraph execution.
package onnx

import "math"

// ONNX tensor element type numbers (subset of onnx.TensorProto.DataType: those used by OCR models and common ones).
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

// OperatorSet is one entry of opset_import.
type OperatorSet struct {
	Domain  string
	Version int64
}

// Model is a parsed ONNX model.
type Model struct {
	IRVersion int64
	Opsets    []OperatorSet
	Producer  string
	Metadata  map[string]string // metadata_props (Paddle exports carry the recognition vocabulary here)
	Graph     *Graph
}

// Opset returns the opset version for domain ("" is the default domain); 0 if undeclared.
func (m *Model) Opset(domain string) int64 {
	for _, os := range m.Opsets {
		if os.Domain == domain {
			return os.Version
		}
	}
	return 0
}

// Graph is a computation graph.
type Graph struct {
	Name         string
	Nodes        []*Node
	Inputs       []ValueInfo
	Outputs      []ValueInfo
	ValueInfos   []ValueInfo // shape declarations for intermediate tensors; optional
	Initializers []*Tensor
}

// CollectConstants flattens Constant nodes of a subgraph into initializers (for
// the handwritten decoder extracting subgraph constant chains).
func (g *Graph) CollectConstants() { g.collectConstants() }

// Initializer returns the weight tensor with the given name, or nil if absent.
func (g *Graph) Initializer(name string) *Tensor {
	for _, t := range g.Initializers {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// collectConstants flattens tensors carried by Constant nodes into initializers
// and removes those nodes from the graph. Paddle-exported model weights all
// appear as Constant nodes (initializers are empty), and the graph builder
// reads parameters uniformly from initializers, so normalize here.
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

// Node is a single operator node in the graph.
type Node struct {
	Name    string
	OpType  string
	Domain  string
	Inputs  []string
	Outputs []string
	Attrs   []Attribute
}

// Attr returns the attribute with the given name, or nil if absent.
func (n *Node) Attr(name string) *Attribute {
	for i := range n.Attrs {
		if n.Attrs[i].Name == name {
			return &n.Attrs[i]
		}
	}
	return nil
}

// Attribute value kinds.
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

// Attribute is a node attribute. Values are collected per field that appears (ONNX attributes are a oneof; usually only one is set).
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
	G       *Graph // g attribute (subgraph: Loop/If body)
}

// Tensor is a weight or constant tensor. Raw references a slice of the parse
// buffer; its holder must not release the backing buffer. Packed fields
// (FloatData etc.) and Raw are mutually exclusive; the form depends on the
// generator.
type Tensor struct {
	Name     string
	Dims     []int64
	DataType int32

	Raw       []byte // raw_data
	FloatData []float32
	Int64Data []int64
	Int32Data []int32

	External  bool   // data_location = EXTERNAL
	ExtPath   string // location in external_data
	ExtOffset int64
	ExtLength int64
}

// NumElements returns the total element count; empty dims (scalar) counts as 1.
func (t *Tensor) NumElements() int64 {
	n := int64(1)
	for _, d := range t.Dims {
		n *= d
	}
	return n
}

// Dim is one shape dimension: a fixed value or symbolic name (dynamic dim).
type Dim struct {
	Value int64
	Param string // non-empty means symbolic dim
}

// ValueInfo declares a graph input/output/intermediate tensor.
type ValueInfo struct {
	Name     string
	ElemType int32
	Shape    []Dim
}

// Floats returns the tensor contents as []float32: raw_data first, otherwise packed float_data.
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

// Int64s returns the tensor contents as []int64.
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

// Int32s returns the tensor contents as []int32.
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

// Bools returns the tensor contents as []bool (1 byte per element from raw_data, or int64_data non-zero).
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
