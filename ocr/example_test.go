package ocr_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/3th1nk/owl"
	"github.com/3th1nk/owl/ocr"
)

// ExampleNew constructs the default engine with the embedded PP-OCRv6 small
// detection/recognition/classification weights and SLANet-plus table weights,
// then wires it into owl.Parse for scanned pages.
func ExampleNew() {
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
