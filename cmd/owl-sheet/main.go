// Command owl-sheet exports a workbook without linking Owl's optional OCR models.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
)

func main() {
	format := flag.String("format", "text", "output format: text, md, json")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: owl-sheet [-format text|md|json] workbook.xlsb")
		os.Exit(2)
	}
	if err := export(flag.Arg(0), *format); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func export(path, format string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	doc, err := owl.Parse(context.Background(), owl.NewSource(path, f))
	if err != nil {
		return err
	}
	var out string
	switch format {
	case "text":
		out = owl.Text(doc)
	case "md":
		out = owl.Markdown(doc)
	case "json":
		b, err := owl.MarshalJSON(doc)
		if err != nil {
			return err
		}
		out = string(b)
	default:
		return fmt.Errorf("unknown output format %q", format)
	}
	_, err = fmt.Fprintln(os.Stdout, out)
	return err
}
