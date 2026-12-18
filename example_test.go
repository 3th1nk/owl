package owl_test

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

// ExampleParse parses in-memory input (the format is detected automatically)
// and projects the resulting IR to Markdown.
func ExampleParse() {
	doc, err := owl.Parse(context.Background(),
		owl.NewSource("note.html", strings.NewReader("<h1>Title</h1><p>Hello <b>owl</b>.</p>")))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(owl.Markdown(doc))
	// Output:
	// ## Title
	//
	// Hello owl.
}

// ExampleParse_withOCR attaches the pure-Go OCR engine for scanned PDFs and
// images. The embedded PP-OCRv6 small and SLANet-plus weights need no setup.
func ExampleParse_withOCR() {
	engine, err := ocr.New()
	if err != nil {
		log.Fatal(err)
	}
	defer engine.Close()

	f, err := os.Open("scan.pdf")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()

	doc, err := owl.Parse(context.Background(), owl.NewSource("scan.pdf", f), owl.WithOCR(engine))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(owl.Markdown(doc))
}

// ExampleRenderPage rasterizes a PDF page independently of Parse. Image
// encoding (PNG/JPEG/WebP) is left to the caller.
func ExampleRenderPage() {
	data, err := os.ReadFile("report.pdf")
	if err != nil {
		log.Fatal(err)
	}
	res, err := owl.RenderPage(context.Background(), data, 1, owl.WithRenderDPI(150))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Image.Bounds().Dx(), res.Image.Bounds().Dy(), res.PageW, res.PageH, res.Rotate)
}

// ExampleDOCX exports the IR to a deterministic DOCX package.
func ExampleDOCX() {
	doc, err := owl.Parse(context.Background(),
		owl.NewSource("note.txt", strings.NewReader("Hello, owl!")))
	if err != nil {
		log.Fatal(err)
	}
	var buf bytes.Buffer
	if err := owl.DOCX(doc, &buf); err != nil {
		log.Fatal(err)
	}
	fmt.Println(buf.Len() > 0)
}

// ExamplePDF exports the IR to PDF. Latin text uses base-14 fonts; CJK text
// requires a TrueType font via owl.WithPDFFont.
func ExamplePDF() {
	doc, err := owl.Parse(context.Background(),
		owl.NewSource("note.txt", strings.NewReader("Hello, owl!")))
	if err != nil {
		log.Fatal(err)
	}
	var buf bytes.Buffer
	if err := owl.PDF(doc, &buf); err != nil {
		log.Fatal(err)
	}
	fmt.Println(buf.Len() > 0)
}
