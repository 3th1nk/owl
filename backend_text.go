package owl

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// parseText parses plain text into IR: splits paragraphs on blank lines and
// uses heuristics to detect numbered headings.
func parseText(ctx context.Context, doc *Document, data []byte) error {
	lines := strings.Split(string(data), "\n")

	// Accumulate paragraph line by line; a blank line ends the paragraph.
	// Record the line range for provenance.
	var (
		para    []string
		first   int // first line number of current paragraph (1-based); 0 means not in a paragraph
		last    int // last line number of current paragraph
		lineNum int
	)
	flush := func() {
		if first == 0 {
			return
		}
		text := strings.Join(para, "\n")
		n := doc.NewNode()
		node := doc.Node(n)
		node.Layer = LayerBody
		node.Text = text
		if level := headingLevel(para[0]); level > 0 {
			node.Type = LabelSectionHeader
			node.Level = level
		} else {
			node.Type = LabelText
		}
		node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: lineRange(first, last)}}}}
		doc.AddChild(doc.Root, n)
		para, first = nil, 0
	}

	for _, line := range lines {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		lineNum++
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if first == 0 {
			first = lineNum
		}
		last = lineNum
		para = append(para, strings.TrimRight(line, "\r"))
	}
	flush()
	return nil
}

// headingLevel infers heading level from the first line, returning 0 if not a
// heading. Recognizes Chinese numbering styles: "di <N> zhang/pian" (chapter/
// part), "di <N> jie" (section), and numeric "1.", "1.2", or "yi," (Chinese
// numeral) prefixes.
var (
	reChapter = regexp.MustCompile(`^第\s*[\d一二三四五六七八九十百]+\s*[章篇]`)
	reSection = regexp.MustCompile(`^第\s*[\d一二三四五六七八九十百]+\s*节`)
	reNumHead = regexp.MustCompile(`^(\d+(?:\.\d+)*)[.、\s]`)
)

func headingLevel(line string) int {
	switch {
	case reChapter.MatchString(line):
		return 1
	case reSection.MatchString(line):
		return 2
	}
	if m := reNumHead.FindStringSubmatch(line); m != nil {
		// "1." is level 1, "1.2" is level 2, and so on.
		return 1 + strings.Count(m[1], ".")
	}
	return 0
}

// lineRange formats a line number range as a provenance locator value.
func lineRange(first, last int) string {
	if first == last {
		return strconv.Itoa(first)
	}
	return strconv.Itoa(first) + "-" + strconv.Itoa(last)
}
