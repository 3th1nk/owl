// Package raster 实现 PDF 页面光栅化（P3 渲染器）：按 OCR 服务级保真
// 把一页 PDF 绘制为位图——路径填充/描边、图像与内联图像、Form
// XObject、裁剪与基本透明混合；文字用嵌入字体轮廓或 base14 替代
// 字体绘制。语义按 ISO 32000 第 8/9 章，容错参照 hayro（Apache-2.0）。
package raster

import "math"

// matrix 为 PDF 仿射矩阵 [a b c d e f]（行向量约定）：
// x' = a*x + c*y + e，y' = b*x + d*y + f。
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

func translate(tx, ty float64) matrix { return matrix{1, 0, 0, 1, tx, ty} }

func scale(sx, sy float64) matrix { return matrix{sx, 0, 0, sy, 0, 0} }

// mul 返回 a × b（先施加 a 再施加 b）。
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

// invert 返回逆矩阵；奇异矩阵返回 false。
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

// scaleFactor 返回矩阵的平均线性缩放（面积缩放开方），用于把用户空间
// 线宽/虚线换算到设备像素。
func (m matrix) scaleFactor() float64 {
	det := math.Abs(m[0]*m[3] - m[1]*m[2])
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return 1
	}
	return math.Sqrt(det)
}
