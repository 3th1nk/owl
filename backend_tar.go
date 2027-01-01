package owl

import "context"

// parseTAR projects a tar container (plain, gzip or bzip2) through the shared
// container walk (parseContainer): one decompression pass in archive order
// under the stored names, `tar.part=entry` listing nodes and the `tar.entries`
// root attribute.

func parseTAR(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	return parseContainer(ctx, doc, data, o, "tar")
}
