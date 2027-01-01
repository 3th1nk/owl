package owl

// parseZIP projects a generic ZIP container: a notes-layer entry listing in
// sorted name order (capped at archiveListCap; with WithRecursion, entries
// whose sniffed format has a backend fold in as attachment content subtrees
// instead). The zip package keeps path semantics (names normalize, duplicates
// collapse), unlike the ordinal listing of Inspect.

import (
	"context"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
)

func parseZIP(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	pkg, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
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
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if strings.HasSuffix(name, "/") {
			continue // directory entry
		}
		data, err := pkg.Read(name)
		if err != nil || len(data) == 0 {
			continue // unreadable/empty entry: listing only mentions readable payloads
		}
		listed = archiveListingStep(ctx, doc, name, data, o, listed, "zip")
	}
	return nil
}
