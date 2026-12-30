package owl

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestIRValidateCalibration(t *testing.T) {
	fixtures := map[string]string{
		"pdf":  "testdata/pdf/span-table.pdf",
		"docx": "testdata/docx/poi-table.docx",
		"doc":  "testdata/doc/sample-doc.doc",
		"rtf":  "testdata/rtf/sample-rtf.rtf",
		"odt":  "testdata/odt/sample-odt.odt",
		"ods":  "testdata/ods/sample-ods.ods",
		"odp":  "testdata/odp/sample-odp.odp",
		"xlsx": "testdata/xlsx/sample-xlsx-multisheet.xlsx",
		"xls":  "testdata/xls/sample-xls.xls",
		"xlsb": "testdata/xlsb/poi-sample.xlsb",
		"pptx": "testdata/pptx/poi-picture-transparency.pptx",
		"ppt":  "testdata/ppt/poi-basic.ppt",
		"eml":  "testdata/eml/sample-attachments.eml",
		"ofd":  "testdata/ofd/ofdrw-helloworld.ofd",
	}
	for name, path := range fixtures {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		doc, err := Parse(context.Background(), NewSource(path, bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: Parse: %v", name, err)
			continue
		}
		if problems := validateIR(doc); len(problems) > 0 {
			t.Errorf("%s: %d IR problems; first: %s", name, len(problems), problems[0])
		}
		// JSON round-trip
		if j, err := MarshalJSON(doc); err == nil {
			if back, err := UnmarshalJSON(j); err == nil {
				if problems := validateIR(back); len(problems) > 0 {
					t.Errorf("%s JSON round-trip: %d problems; first: %s", name, len(problems), problems[0])
				}
			} else {
				t.Errorf("%s UnmarshalJSON: %v", name, err)
			}
		}
	}
	// inline text-family formats
	inline := map[string]string{
		"html":     "<html><head><title>t</title></head><body><h1>H</h1><p>para</p><table><tr><td>c</td></tr></table></body></html>",
		"markdown": "# H\n\ntext\n",
		"txt":      "line\n",
		"csv":      "a,b\n1,2\n",
	}
	for name, data := range inline {
		doc, err := Parse(context.Background(), NewSource("t."+name, strings.NewReader(data)))
		if err != nil {
			t.Errorf("%s: Parse: %v", name, err)
			continue
		}
		if problems := validateIR(doc); len(problems) > 0 {
			t.Errorf("%s: %d IR problems; first: %s", name, len(problems), problems[0])
		}
	}
	// msg + zip via writers
	xlsx, _ := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	msgData := buildMSG(t, "s", "f", []byte("body"), map[string][]byte{"a.xlsx": xlsx})
	doc, err := Parse(context.Background(), NewSource("m.msg", bytes.NewReader(msgData)), WithRecursion(2))
	if err != nil {
		t.Fatalf("msg: %v", err)
	}
	if problems := validateIR(doc); len(problems) > 0 {
		t.Errorf("msg: %d IR problems; first: %s", len(problems), problems[0])
	}
	zipData := buildZIP(t, map[string][]byte{"a.xlsx": xlsx, "t.txt": []byte("txt body")})
	doc2, err := Parse(context.Background(), NewSource("a.zip", bytes.NewReader(zipData)), WithRecursion(2))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	if problems := validateIR(doc2); len(problems) > 0 {
		t.Errorf("zip: %d IR problems; first: %s", len(problems), problems[0])
	}
}

// TestIRValidateAllFixtures: every parseable fixture in testdata, one pass.
func TestIRValidateAllFixtures(t *testing.T) {
	dirs := []string{"testdata/pdf", "testdata/docx", "testdata/doc", "testdata/rtf", "testdata/odt",
		"testdata/ods", "testdata/odp", "testdata/xlsx", "testdata/xls", "testdata/xlsb",
		"testdata/pptx", "testdata/ppt", "testdata/eml", "testdata/ofd"}
	total := 0
	bad := 0
	for _, dir := range dirs {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if f.IsDir() || strings.HasSuffix(f.Name(), ".sha256") {
				continue
			}
			path := dir + "/" + f.Name()
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			doc, err := Parse(context.Background(), NewSource(path, bytes.NewReader(data)))
			if err != nil {
				continue // encrypted fixtures without a password are expected to fail
			}
			total++
			if problems := validateIR(doc); len(problems) > 0 {
				bad++
				t.Errorf("%s: %d IR problems; first: %s", path, len(problems), problems[0])
			}
		}
	}
	t.Logf("validated %d fixtures, %d with problems", total, bad)
}

// Negative check: the validator must catch deliberately broken documents.
func TestIRValidatorCatches(t *testing.T) {
	mk := func() *Document {
		doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
		return doc
	}
	// duplicate child + wrong reciprocal link
	doc := mk()
	a := doc.NewNode()
	an := doc.Node(a)
	an.Type, an.Layer, an.Text = LabelText, LayerBody, "a"
	b := doc.NewNode()
	bn := doc.Node(b)
	bn.Type, bn.Layer, bn.Text = LabelText, LayerBody, "b"
	bn.Parent = 0 // wrong: claims no parent
	doc.AddChild(doc.Root, a)
	doc.AddChild(doc.Root, a) // duplicate
	doc.AddChild(doc.Root, b)
	if problems := validateIR(doc); len(problems) == 0 {
		t.Errorf("validator missed the duplicate child / broken reciprocal link")
	}
	// bad media index
	doc2 := mk()
	p := doc2.NewNode()
	pn := doc2.Node(p)
	pn.Type, pn.Layer = LabelPicture, LayerBody
	pn.Media = &MediaRef{Index: 7}
	doc2.AddChild(doc2.Root, p)
	if problems := validateIR(doc2); len(problems) == 0 {
		t.Errorf("validator missed the out-of-range media index")
	}
}
