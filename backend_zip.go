package owl

import "context"

// parseZIP projects a generic ZIP container through the shared container
// walk (parseContainer): entries in central-directory order under their stored
// names, `zip.part=entry` listing nodes and the `zip.entries` root attribute.

func parseZIP(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	return parseContainer(ctx, doc, data, o, "zip")
}
