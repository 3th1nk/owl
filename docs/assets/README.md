# 品牌资产 · owl 标识 v1.0

owl 的品牌标识：戴圆框眼镜与学位帽、系领结的猫头鹰，站在一行文档上。
原创矢量造型（非 Gopher 衍生）。品牌配色：主体 `#00ADD8` / 翼羽
`#0089AC` / 面盘 `#FFF7E8` / 描边 `#0E2A3A`。

## 文件

| 文件 | 用途 |
|---|---|
| `mark-color.svg` | 主标志 · 彩色。README / 站点 / pkg.go.dev 首选 |
| `mark-reverse.svg` | 深色背景版（白描边），勿直接放白底 |
| `mark-mono.svg` | 单色版，印刷 / 水印 |
| `lockup-horizontal.svg` | 横向组合：Mark + owl 字标 + 英文副标（矢量源） |
| `lockup-horizontal.png` | 上者的栅格锁定版——**README 头图用这张**：pkg.go.dev 的图片管线不放行 SVG，GitHub 双平台均确定渲染 |
| `lockup-vertical.svg` | 竖向组合：同上竖排 |
| `mark-512.png` | 彩色主标 512 px 透明 PNG（不便用 SVG 的场景） |

## 使用规范

- **间距**：Mark 与字标 ≥ 0.5 × mark 高度；四周保护距 ≥ 0.25 × mark 高度。
- **最小尺寸**：主标 32 px；横向 lockup 宽 ≥ 240 px。
- **深色底**：用 `mark-reverse` + 白色字标，不得直接用彩色版。
- **禁止**：拉伸、旋转、换色、加投影、改眼镜形状。

字标为**owl**（库名小写），副标「UNIVERSAL DOCUMENT PARSING」；
logo 内不使用中文文案。SVG 里的字标与副标为系统无衬线字体栈文字
（非轮廓，渲染随平台字体），README 头图请用 PNG 锁定版；正式印刷
前建议对 SVG 转曲。
