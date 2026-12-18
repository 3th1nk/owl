package raster

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// TestRenderCorpusSmoke 为可选语料冒烟：OWL_CORPUS_SMOKE=1 时扫描
// OWL_PDF_CORPUS（缺省 /tmp/pdf-corpus）全部 PDF，逐文件渲染首页并
// 汇总成功/失败与降级告警（仅开发期校验用，不参与常规 CI）。
func TestRenderCorpusSmoke(t *testing.T) {
	if os.Getenv("OWL_CORPUS_SMOKE") == "" {
		t.Skip("设置 OWL_CORPUS_SMOKE=1 启用语料冒烟")
	}
	dir := os.Getenv("OWL_PDF_CORPUS")
	if dir == "" {
		dir = "/tmp/pdf-corpus"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取语料目录: %v", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	ok, failed, noPage, openErr, empty := 0, 0, 0, 0, 0
	warnCount := map[string]int{}
	var failNames []string
	var blankNames []string
	start := time.Now()
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			openErr++
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			openErr++
			continue
		}
		root := pdf.Root()
		if root == nil {
			openErr++
			continue
		}
		pagesDict, okp := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
		if !okp {
			openErr++
			continue
		}
		pages := collectTestPages(pdf, pagesDict)
		if len(pages) == 0 {
			noPage++
			continue
		}
		pg, err := RenderPage(pdf, pages[0], Options{DPI: 72, Context: t.Context()})
		if err != nil {
			failed++
			if len(failNames) < 20 {
				failNames = append(failNames, filepath.Base(path)+": "+err.Error())
			}
			continue
		}
		ok++
		nonWhite := false
		for i := 0; i < len(pg.Image.Pix); i += 4 {
			if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
				nonWhite = true
				break
			}
		}
		if !nonWhite {
			empty++
			var ws []string
			for w := range pg.Warnings {
				ws = append(ws, w)
			}
			sort.Strings(ws)
			if out := os.Getenv("OWL_BLANK_OUT"); out != "" {
				f, _ := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				if f != nil {
					f.WriteString(filepath.Base(path) + " [" + strings.Join(ws, ",") + "]\n")
					f.Close()
				}
			}
			if len(blankNames) < 12 {
				blankNames = append(blankNames, filepath.Base(path)+" ["+strings.Join(ws, ",")+"]")
			}
		}
		for w, n := range pg.Warnings {
			warnCount[w] += n
		}
	}
	t.Logf("语料冒烟: 文件 %d 成功 %d 失败 %d 无页 %d 打开失败 %d 渲染空白 %d 用时 %s",
		len(files), ok, failed, noPage, openErr, empty, time.Since(start).Round(time.Millisecond))
	if len(failNames) > 0 {
		t.Logf("失败样例:\n%s", strings.Join(failNames, "\n"))
	}
	if len(blankNames) > 0 {
		t.Logf("空白样例:\n%s", strings.Join(blankNames, "\n"))
	}
	type wc struct {
		k string
		n int
	}
	var ws []wc
	for k, n := range warnCount {
		ws = append(ws, wc{k, n})
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].n > ws[j].n })
	for i := 0; i < len(ws) && i < 15; i++ {
		t.Logf("告警 %s: %d", ws[i].k, ws[i].n)
	}
}

// TestAnalyzePages 统计目录内 PDF 首页的 Analyze 结果（验证 OCR 快路径
// 判定与图文混排覆盖）。OWL_ANALYZE_DIR 指定目录，只扫前 OWL_ANALYZE_LIMIT 个。
func TestAnalyzePages(t *testing.T) {
	dir := os.Getenv("OWL_ANALYZE_DIR")
	if dir == "" {
		t.Skip("设置 OWL_ANALYZE_DIR 启用")
	}
	limit := 100
	if v := os.Getenv("OWL_ANALYZE_LIMIT"); v != "" {
		limit = 0
		for _, c := range v {
			if c >= '0' && c <= '9' {
				limit = limit*10 + int(c-'0')
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取: %v", err)
	}
	n, simple, images, complex, noImg, errN := 0, 0, 0, 0, 0, 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		if n >= limit {
			break
		}
		n++
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			errN++
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			errN++
			continue
		}
		pagesDict, _ := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
		pages := collectTestPages(pdf, pagesDict)
		if len(pages) == 0 {
			errN++
			continue
		}
		st, err := AnalyzePage(pdf, pages[0])
		if err != nil {
			errN++
			continue
		}
		switch {
		case st.Images == 0:
			noImg++
		case st.SimpleFullImage():
			simple++
		case st.Images == 1:
			images++
		default:
			complex++
		}
	}
	t.Logf("Analyze：%d 页，单张整页图快路径 %d，单图但非简页 %d，多图/混排 %d，无图 %d，错误 %d",
		n, simple, images, complex, noImg, errN)
}

// TestRenderOne 为单文件调试入口：OWL_RENDER_FILE 指定 PDF，
// OWL_RENDER_OUT 指定 PNG 输出路径（可选），OWL_RENDER_DPI 指定分辨率。
func TestRenderOne(t *testing.T) {
	path := os.Getenv("OWL_RENDER_FILE")
	if path == "" {
		t.Skip("设置 OWL_RENDER_FILE 启用单文件渲染调试")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取: %v", err)
	}
	pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("打开: %v", err)
	}
	pagesDict, _ := pdf.Resolve(pdf.Root().Get("Pages")).(*syntax.Dict)
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("无页面")
	}
	dpi := 72.0
	if v := os.Getenv("OWL_RENDER_DPI"); v != "" {
		dpi = 0
		for _, c := range v {
			if c >= '0' && c <= '9' {
				dpi = dpi*10 + float64(c-'0')
			}
		}
	}
	pg, err := RenderPage(pdf, pages[0], Options{DPI: dpi, Context: t.Context()})
	if err != nil {
		t.Fatalf("渲染: %v", err)
	}
	dark := 0
	for i := 0; i < len(pg.Image.Pix); i += 4 {
		if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
			dark++
		}
	}
	t.Logf("页面 %dx%d 非白像素 %d 告警 %v", pg.Width, pg.Height, dark, pg.Warnings)
	if out := os.Getenv("OWL_RENDER_OUT"); out != "" {
		if err := writePNG(out, pg.Image); err != nil {
			t.Fatalf("写 PNG: %v", err)
		}
		t.Logf("已写出 %s", out)
	}
}

// TestRenderCorpusFullPage 语料全页渲染（OWL_CORPUS_FULLPAGE=1 启用）：
// 1127 文件的全部页面逐页渲染，统计成功率、空白与告警分布——公共
// 渲染 API（owl.RenderPNG）的全页验证底数。
func TestRenderCorpusFullPage(t *testing.T) {
	if os.Getenv("OWL_CORPUS_FULLPAGE") == "" {
		t.Skip("设置 OWL_CORPUS_FULLPAGE=1 启用语料全页渲染")
	}
	dir := os.Getenv("OWL_PDF_CORPUS")
	if dir == "" {
		dir = "/tmp/pdf-corpus"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取语料目录: %v", err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".pdf") {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	sort.Strings(files)
	var filesOk, pages, failed, blank int
	var failNames, blankNames []string
	warnCount := map[string]int{}
	start := time.Now()
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pdf, err := syntax.OpenWithContext(t.Context(), data, syntax.DefaultLimits(), "")
		if err != nil {
			continue
		}
		root := pdf.Root()
		if root == nil {
			continue
		}
		pagesDict, okp := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
		if !okp {
			continue
		}
		pgs := collectTestPages(pdf, pagesDict)
		if len(pgs) == 0 {
			continue
		}
		filesOk++
		fileFailed := false
		for _, pd := range pgs {
			pg, err := RenderPage(pdf, pd, Options{DPI: 72, Context: t.Context()})
			if err != nil {
				failed++
				fileFailed = true
				if len(failNames) < 30 {
					failNames = append(failNames, filepath.Base(path)+": "+err.Error())
				}
				continue
			}
			pages++
			nonWhite := 0
			for i := 0; i+3 < len(pg.Image.Pix); i += 4 {
				if pg.Image.Pix[i] != 255 || pg.Image.Pix[i+1] != 255 || pg.Image.Pix[i+2] != 255 {
					nonWhite++
				}
			}
			if nonWhite == 0 {
				blank++
				if len(blankNames) < 100 {
					blankNames = append(blankNames, filepath.Base(path))
				}
			}
			for k, v := range pg.Warnings {
				warnCount[k] += v
			}
		}
		if fileFailed {
			t.Logf("页渲染失败: %s", filepath.Base(path))
		}
	}
	t.Logf("全页渲染: 文件 %d/%d 页 %d 失败 %d 空白 %d 用时 %s",
		filesOk, len(files), pages, failed, blank, time.Since(start))
	t.Logf("告警分布: %v", warnCount)
	if len(failNames) > 0 {
		t.Logf("失败样例: %v", failNames)
	}
	if len(blankNames) > 0 {
		t.Logf("空白样例(至多100): %v", blankNames)
	}
}
