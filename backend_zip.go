package owl

// ZIP backend: generic zip containers. Without recursion the parse emits an
// entry listing (capped); with WithRecursion, entries whose sniffed format
// has a backend fold in as attachment content subtrees, and unsupported
// entries stay in the listing.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/detect"
)

// zipListCap bounds the entry listing emitted for a container: a 20k-entry
// archive would otherwise flood the text flow with filename noise.
const zipListCap = 200

func parseZIP(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	pkg, err := openZipPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	names := pkg.Names()
	sort.Strings(names)

	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	root.Attrs["zip.entries"] = len(names)

	listed := 0
	for _, name := range names {
		if strings.HasSuffix(name, "/") {
			continue // directory entry
		}
		data, err := pkg.Read(name)
		if err != nil || len(data) == 0 {
			continue // unreadable/empty entry: listing only mentions readable payloads
		}
		// Recursion: supported formats fold in as content subtrees.
		if o.recursion != nil && listed < maxAttachmentFiles &&
			supportedAttachmentFormat(Format(detect.Sniff(name, data))) {
			if listed >= zipListCap {
				// fallthrough: recursion is not bounded by the listing cap
			}
			merged := parseAttachmentDocument(ctx, doc, doc.Root, name, data, o)
			if merged {
				continue
			}
		}
		if listed >= zipListCap {
			continue // listing cap reached; only recursed content is emitted
		}
		listed++
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = fmt.Sprintf("%s (%d bytes)", name, len(data))
		n.Attrs = Attrs{"zip.part": "entry"}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "zip-entry:" + name}}}}
		doc.AddChild(doc.Root, id)
	}
	return nil
}
