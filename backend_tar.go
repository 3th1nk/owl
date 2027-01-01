package owl

// parseTAR projects a tar container (plain, gzip or bzip2): one pass over the
// stream yields a notes-layer entry listing in archive order (capped at
// archiveListCap; with WithRecursion, supported entries fold in as attachment
// content subtrees instead). As in the zip backend, unreadable or empty
// entries are skipped; the payloads materialized by one parse share the
// archive read cap, and the pass itself is bounded by the scan cap.

import (
	"context"
	"errors"

	"github.com/3th1nk/owl/internal/archive"
)

// errArchiveReadBudget stops the listing walk once the materialized payloads
// reached archiveReadCap; it is not a parse failure.
var errArchiveReadBudget = errors.New("owl: archive read budget reached")

func parseTAR(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return err
	}
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	root.Attrs["tar.entries"] = len(c.Entries())

	listed := 0
	var read int64
	err = c.Walk(ctx, func(e archive.Entry, payload []byte, err error) error {
		if err != nil || len(payload) == 0 {
			return nil // unreadable/empty entry: listing only mentions readable payloads
		}
		read += int64(len(payload))
		if read > archiveReadCap {
			return errArchiveReadBudget
		}
		listed = archiveListingStep(ctx, doc, e.Name, payload, o, listed, "tar")
		return nil
	})
	if errors.Is(err, errArchiveReadBudget) {
		return nil
	}
	return err
}
