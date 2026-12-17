package ocr

// OCR 路径的 RTL 归一：识别模型按**视觉序**输出 RTL 脚本的行文本
// （图像自左向右的字符顺序，即"م ل ا ع ل ا ب ..."），而逻辑序应为
// 原文顺序（"مرحبا بالعالم"）。PDF 文本路径已有 RTL 归一（装配层的
// isRTLText/bidiLine），图像/扫描件路径此前没有——多语种识别接入后
// 阿拉伯文等 RTL 脚本的输出是倒的。
//
// 口径：以行为单位判定（RTL 字符过半即判 RTL），整行按 rune 反转。
// 混合行（数字/拉丁夹在 RTL 文本中）不做 run 级切分——简化处理，
// 与 PDF 路径的行级判定同层级。

// isRTLChar 判是否为双向 RTL 字符（主要文种：希伯来、阿拉伯、叙利亚、
// 塔阿那、NKo、萨马利亚、曼达亚）。
func isRTLChar(r rune) bool {
	switch {
	case r >= 0x0590 && r <= 0x05FF: // 希伯来
		return true
	case r >= 0x0600 && r <= 0x07BF: // 阿拉伯、叙利亚、阿拉伯补充
		return true
	case r >= 0x0800 && r <= 0x083F: // 萨马利亚
		return true
	case r >= 0x0840 && r <= 0x085F: // 曼达亚
		return true
	case r >= 0x08A0 && r <= 0x08FF: // 阿拉伯扩展-A
		return true
	case r >= 0xFB1D && r <= 0xFDFF: // 希伯来/阿拉伯呈现形式
		return true
	case r >= 0xFE70 && r <= 0xFEFF: // 阿拉伯补充-B
		return true
	}
	return false
}

// rtlNormalize 把视觉序的 RTL 行文本转为逻辑序；非 RTL 行原样返回。
func rtlNormalize(s string) string {
	if s == "" {
		return s
	}
	rtl, total := 0, 0
	for _, r := range s {
		if r == ' ' || r == '\n' {
			continue
		}
		total++
		if isRTLChar(r) {
			rtl++
		}
	}
	if total == 0 || rtl*2 <= total {
		return s
	}
	rs := []rune(s)
	for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
		rs[i], rs[j] = rs[j], rs[i]
	}
	return string(rs)
}

// rtlNormalizeAll 批量归一（保持顺序）。
func rtlNormalizeAll(texts []string) {
	for i, t := range texts {
		texts[i] = rtlNormalize(t)
	}
}
