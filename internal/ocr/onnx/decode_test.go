package onnx

import (
	"os"
	"path/filepath"
	"testing"
)

func mustParseFile(t *testing.T, name string) *Model {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读夹具 %s: %v", name, err)
	}
	m, err := Parse(data)
	if err != nil {
		t.Fatalf("解析 %s: %v", name, err)
	}
	return m
}

func TestParseConvGraph(t *testing.T) {
	m := mustParseFile(t, "conv_graph.onnx")
	if m.IRVersion != 10 {
		t.Errorf("ir_version = %d, 期望 10", m.IRVersion)
	}
	if got := m.Opset(""); got != 11 {
		t.Errorf("opset = %d, 期望 11", got)
	}
	g := m.Graph
	if len(g.Nodes) != 4 {
		t.Fatalf("节点数 = %d, 期望 4", len(g.Nodes))
	}
	conv := g.Nodes[0]
	if conv.OpType != "Conv" {
		t.Fatalf("node0 op_type = %q", conv.OpType)
	}
	for name, want := range map[string][]int64{
		"kernel_shape": {3, 3},
		"strides":      {1, 1},
		"pads":         {1, 1, 1, 1},
		"dilations":    {1, 1},
	} {
		a := conv.Attr(name)
		if a == nil {
			t.Fatalf("Conv 缺属性 %s", name)
		}
		if a.Kind != KindInts {
			t.Errorf("属性 %s kind = %v", name, a.Kind)
		}
		if len(a.Ints) != len(want) {
			t.Fatalf("属性 %s = %v, 期望 %v", name, a.Ints, want)
		}
		for i := range want {
			if a.Ints[i] != want[i] {
				t.Errorf("属性 %s[%d] = %d, 期望 %d", name, i, a.Ints[i], want[i])
			}
		}
	}
	if a := conv.Attr("group"); a == nil || a.I != 1 {
		t.Errorf("Conv group 属性错误: %v", a)
	}

	// initializer 三种存储形态
	w := g.Initializer("w")
	if w == nil || w.DataType != Float || len(w.Raw) != 18*4 {
		t.Fatalf("w 张量异常: %+v", w)
	}
	wf := w.Floats()
	if len(wf) != 18 || wf[0] != 0 || wf[17] != 17 {
		t.Errorf("w.Floats() 末值 = %v…%v, 期望 0…17", wf[0], wf[17])
	}
	b := g.Initializer("b")
	if b == nil || b.Raw != nil || len(b.FloatData) != 3 {
		t.Fatalf("b 应为 packed float_data: %+v", b)
	}
	if b.FloatData[1] != -1.0 {
		t.Errorf("b.FloatData[1] = %v, 期望 -1", b.FloatData[1])
	}
	if len(b.Floats()) != 3 {
		t.Errorf("b.Floats() 长度 = %d", len(b.Floats()))
	}
	bias := g.Initializer("bias")
	if bias == nil || len(bias.Int64Data) != 3 || bias.Int64Data[2] != 3 {
		t.Fatalf("bias 应为 packed int64_data: %+v", bias)
	}
	if len(bias.Int64s()) != 3 || bias.Int64s()[0] != 1 {
		t.Errorf("bias.Int64s() 异常: %v", bias.Int64s())
	}

	// 输入符号维与中间 value_info
	if len(g.Inputs) != 1 || g.Inputs[0].Name != "x" {
		t.Fatalf("输入 = %+v", g.Inputs)
	}
	shape := g.Inputs[0].Shape
	if len(shape) != 4 || shape[0].Param != "dynamic_batch" || shape[1].Value != 2 {
		t.Errorf("x 形状 = %+v", shape)
	}
	if len(g.ValueInfos) != 1 || g.ValueInfos[0].Name != "pool_out" {
		t.Fatalf("value_info = %+v", g.ValueInfos)
	}

	// ReduceMean 的 ints 属性
	rm := g.Nodes[3]
	a := rm.Attr("axes")
	if a == nil || len(a.Ints) != 2 || a.Ints[0] != 2 || a.Ints[1] != 3 {
		t.Errorf("ReduceMean axes = %+v", a)
	}
	if a := rm.Attr("keepdims"); a == nil || a.I != 0 {
		t.Errorf("ReduceMean keepdims = %+v", a)
	}
}

func TestParseAttrGraph(t *testing.T) {
	m := mustParseFile(t, "attr_graph.onnx")
	if m.IRVersion != 9 {
		t.Errorf("ir_version = %d", m.IRVersion)
	}
	if m.Opset("") != 9 || m.Opset("com.test") != 3 {
		t.Errorf("opsets = %+v", m.Opsets)
	}
	if len(m.Graph.Nodes) != 1 {
		t.Fatalf("节点数 = %d", len(m.Graph.Nodes))
	}
	// Constant 节点拉平为 initializer（名 = 节点输出名），不再出现在节点表
	c := m.Graph.Initializer("c")
	if c == nil || c.DataType != Float {
		t.Fatalf("Constant 拉平 initializer = %+v", c)
	}
	f := c.Floats()
	if len(f) != 2 || f[0] != 1.25 || f[1] != 2.5 {
		t.Errorf("常量张量 = %v", f)
	}
	r := m.Graph.Nodes[0]
	if a := r.Attr("mode"); a == nil || a.Kind != KindString || a.S != "nearest" {
		t.Errorf("Resize mode = %+v", a)
	}
	// 外部数据声明
	x := m.Graph.Initializer("x")
	if x == nil || !x.External {
		t.Fatalf("x 应为外部数据: %+v", x)
	}
	if x.ExtPath != "weights.bin" || x.ExtOffset != 64 || x.ExtLength != 12 {
		t.Errorf("外部数据声明 = %s %d %d", x.ExtPath, x.ExtOffset, x.ExtLength)
	}
}

// TestUnpackedFields 覆盖 unpacked（逐元素 wire type）路径：老生成器可能不 packed。
func TestUnpackedFields(t *testing.T) {
	// TensorProto{name="t", dims=[3] unpacked, data_type=FLOAT, float_data=[1,2,3] unpacked}
	data := []byte{
		0x08, 0x03, // dims = 3（varint 单个）
		0x10, 0x01, // data_type = FLOAT
		0x25, 0x00, 0x00, 0x80, 0x3f, // float_data 1.0（field 4 的 fixed32 单值形态）
		0x25, 0x00, 0x00, 0x00, 0x40, // float_data 2.0
		0x25, 0x00, 0x00, 0x40, 0x40, // float_data 3.0
		0x42, 0x01, 't', // name
	}
	if _, err := Parse(data); err == nil {
		t.Fatal("顶层非 ModelProto，应报无 graph 或跳过后失败")
	}
	// 直接按 TensorProto 解：包一层只有一个 initializer 字段的 Graph
	graph := append([]byte{0x2a, byte(len(data))}, data...) // field 5 (initializer)
	g, err := decodeGraph(&cursor{b: graph})
	if err != nil {
		t.Fatalf("decodeGraph: %v", err)
	}
	tt := g.Initializers[0]
	if len(tt.FloatData) != 3 || tt.FloatData[0] != 1 || tt.FloatData[2] != 3 {
		t.Errorf("unpacked float_data = %v", tt.FloatData)
	}

	// int64 unpacked
	idata := []byte{
		0x08, 0x02, // dims = 2
		0x10, 0x07, // data_type = INT64
		0x38, 0x0a, // int64_data 10
		0x38, 0x14, // int64_data 20
		0x42, 0x01, 'u', // name
	}
	igraph := append([]byte{0x2a, byte(len(idata))}, idata...) // field 5
	g2, err := decodeGraph(&cursor{b: igraph})
	if err != nil {
		t.Fatalf("decodeGraph int64: %v", err)
	}
	iu := g2.Initializers[0]
	if len(iu.Int64Data) != 2 || iu.Int64Data[0] != 10 || iu.Int64Data[1] != 20 {
		t.Errorf("unpacked int64_data = %v", iu.Int64Data)
	}
}

func TestParseTruncated(t *testing.T) {
	// 截断的长度前缀：声明 100 字节但只有 3 字节
	data := []byte{0x0a, 0x64, 0x08, 0x01}
	if _, err := Parse(data); err == nil {
		t.Fatal("截断输入应报错")
	}
}

// realModelOpCounts 为三个真实模型的算子计数期望值，由 Python onnx 库生成
// （2026-12-12，onnx 1.23.2，ModelScope RapidAI/RapidOCR resolve/v3.10.0 权重）：
//
//	python3 -c "import onnx, collections; m = onnx.load('<模型>', load_external_data=False); \
//	  print(sorted(collections.Counter(n.op_type for n in m.graph.node).items()))"
//
// 本测试逐项对比 Go 读取器与该参照的计数（第三方印证）。
var realModelOpCounts = map[string]map[string]int{
	"det_small": {
		"Add": 111, "Concat": 2, "Conv": 83, "ConvTranspose": 2, "Div": 13,
		"Erf": 13, "GlobalAveragePool": 8, "HardSigmoid": 13, "Identity": 147,
		"MaxPool": 1, "Mul": 39, "ReduceMean": 5, "Relu": 20, "Resize": 6, "Sigmoid": 1,
	},
	"rec_small": {
		"Add": 105, "AveragePool": 1, "BatchNormalization": 3, "Concat": 3,
		"Conv": 57, "Div": 18, "Erf": 13, "HardSigmoid": 5, "Identity": 135,
		"MatMul": 13, "MaxPool": 1, "Mul": 43, "Pow": 5, "ReduceMean": 15,
		"Relu": 10, "Reshape": 7, "Shape": 2, "Sigmoid": 5, "Slice": 8,
		"Softmax": 3, "Sqrt": 5, "Squeeze": 8, "Sub": 5, "Transpose": 9, "Unsqueeze": 1,
	},
	"cls": {
		"Add": 5, "BatchNormalization": 27, "Concat": 1, "Conv": 32,
		"GlobalAveragePool": 3, "HardSigmoid": 30, "Identity": 7, "MatMul": 1,
		"Mul": 31, "Relu": 2, "Reshape": 1, "Shape": 1, "Slice": 1, "Softmax": 1,
	},
}

// TestRealModels 用本地真实模型（small 三件套）实测解码：ir/opset、算子清单
// 对上台账与 Python 参照；initializer 无外部数据、dtype 仅 Float/Int64。
// 设 OWL_S0B_MODELS=<模型目录> 启用；CI 与无模型环境跳过。
// 文件名两套并试：ModelScope 原名与本地短名。
func TestRealModels(t *testing.T) {
	dir := os.Getenv("OWL_S0B_MODELS")
	if dir == "" {
		t.Skip("未设 OWL_S0B_MODELS，跳过真实模型实测")
	}
	cases := []struct {
		key      string
		files    []string
		nodes    int
		convAll  int
		convDeep int // group > 1 的 Conv
		opset    int64
	}{
		{"det_small", []string{"PP-OCRv6_det_small.onnx", "v6_det_small.onnx"}, 464, 83, 17, 11},
		{"rec_small", []string{"PP-OCRv6_rec_small.onnx", "v6_rec_small.onnx"}, 480, 57, 14, 11},
		{"cls", []string{"ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx", "cls_x1.onnx"}, 143, 32, 13, 9},
	}
	for _, tc := range cases {
		var path string
		for _, name := range tc.files {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				path = filepath.Join(dir, name)
				break
			}
		}
		if path == "" {
			t.Skipf("%s: 目录 %s 下无 %v", tc.key, dir, tc.files)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Skipf("读 %s: %v", path, err)
		}
		m, err := Parse(data)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		t.Run(tc.key, func(t *testing.T) {
			if m.IRVersion != 10 || m.Opset("") != tc.opset {
				t.Errorf("ir=%d opset=%d, 期望 10/%d", m.IRVersion, m.Opset(""), tc.opset)
			}
			if len(m.Graph.Nodes) != tc.nodes {
				t.Errorf("节点数 = %d, 期望 %d", len(m.Graph.Nodes), tc.nodes)
			}
			counts := map[string]int{}
			var convAll, convDeep int
			for _, n := range m.Graph.Nodes {
				counts[n.OpType]++
				if n.OpType != "Conv" {
					continue
				}
				convAll++
				if a := n.Attr("group"); a != nil && a.I > 1 {
					convDeep++
				}
			}
			if convAll != tc.convAll || convDeep != tc.convDeep {
				t.Errorf("Conv = %d（深度 %d）, 期望 %d（深度 %d）", convAll, convDeep, tc.convAll, tc.convDeep)
			}
			want := realModelOpCounts[tc.key]
			if len(counts) != len(want) {
				t.Errorf("算子种类 = %d, 期望 %d（%v vs %v）", len(counts), len(want), counts, want)
			}
			for op, w := range want {
				if counts[op] != w {
					t.Errorf("算子 %s = %d, 期望 %d", op, counts[op], w)
				}
			}
			// 权重抽查：无外部数据（单文件内嵌），dtype 只允许 Float（权重）与 Int64（形状常量）
			var bytes int64
			for _, init := range m.Graph.Initializers {
				if init.External {
					t.Errorf("initializer %s 为外部数据, 不符合预期", init.Name)
				}
				if init.DataType != Float && init.DataType != Int64 {
					t.Errorf("initializer %s dtype = %d", init.Name, init.DataType)
				}
				bytes += int64(len(init.Raw))
			}
			t.Logf("%s: %d 节点, Conv %d（深度 %d）, initializer %d 个 %d MB", tc.key,
				len(m.Graph.Nodes), convAll, convDeep, len(m.Graph.Initializers), bytes>>20)
		})
	}
}
