#!/bin/sh
# Generate Tagged PDF evaluation corpus (structure-tree heading batch, 2026-12-13).
#
# The corpus is "generated" rather than "fetched": three generator families
# -- LibreOffice (Word export equivalent, primary scenario), Microsoft Edge
# (Chromium print pipeline), typst (modern LaTeX alternative) -- produce it
# from Apache POI test-data docx files and source documents embedded in this
# script. Generator output contains timestamps and other volatile fields, so no
# byte-level reproducibility check -- anchor on source documents
# (tools/ooxml-corpus.sha256) and tool versions; SHA-256 of committed small
# samples is pinned in testdata/README.md.
#
# Dependencies:
#   LibreOffice >= 26.8 (SOFFICE env var to specify soffice executable)
#   Microsoft Edge or Chrome (BROWSER env var, headless printing)
#   typst >= 0.15 (TYPST env var; default compile produces tagged PDF)
#   Apache POI docx corpus (run tools/fetch-ooxml-corpus.sh first)
# Output: ${TAGGED_CORPUS:-/tmp/tagged-corpus}/lo|edge|typst/
# Evaluation: outline_gt.py (bookmark ground truth) + headings + outline_eval.py.
set -e
DEST="${TAGGED_CORPUS:-/tmp/tagged-corpus}"
OOXML="${OOXML_CORPUS:-/tmp/ooxml-corpus/poi/document}"
SOFFICE="${SOFFICE:-/tmp/tagged-corpus-src/LibreOffice.app/Contents/MacOS/soffice}"
BROWSER="${BROWSER:-/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge}"
TYPST="${TYPST:-/tmp/tagged-corpus-src/typst-aarch64-apple-darwin/typst}"

# --- LibreOffice batch: POI docx -> tagged PDF (all 111 convertible samples
# carry a structure tree; bookmarks only come from Heading styles, ~1/5 samples have them).
mkdir -p "$DEST/lo"
"$SOFFICE" --headless -env:UserInstallation=file:///tmp/lo-tagged-profile \
	--convert-to pdf --outdir "$DEST/lo" "$OOXML"/*.docx || true
echo "LibreOffice: $(ls "$DEST/lo" | wc -l | tr -d ' ') PDFs"

# --- Edge/Chrome: headless print of rich H1-H6 heading HTML (ground truth = source
# HTML h1..h6; bookmarks need separate injection or use the source document).
mkdir -p "$DEST/edge"
cat > "$DEST/edge/rich.html" <<'HTML'
<!DOCTYPE html><html><head><meta charset="utf-8"><title>Rich Headings</title></head><body>
<h1>Getting Started</h1><p>Intro paragraph of the getting started guide.</p>
<h2>Installation</h2><p>How to install the software.</p>
<h3>Prerequisites</h3><p>Things you need first.</p>
<h3>Setup Steps</h3><p>Step by step instructions.</p>
<h2>Configuration</h2><p>Config file reference.</p>
<h3>Basic Options</h3><p>Common options described.</p>
<h4>Advanced Options</h4><p>Rarely used options.</p>
<h5>Experimental Flags</h5><p>Flags under development.</p>
<h6>Internal Knobs</h6><p>Do not touch these.</p>
<h2>Troubleshooting</h2><p>Common problems and fixes.</p>
</body></html>
HTML
"$BROWSER" --headless --disable-gpu --no-pdf-header-footer \
	--print-to-pdf="$DEST/edge/rich.pdf" "$DEST/edge/rich.html"
echo "Edge: $(ls "$DEST/edge"/*.pdf | wc -l | tr -d ' ') PDFs"

# --- typst: H1-H6 six heading levels (default compile is tagged + bookmarked at once).
mkdir -p "$DEST/typst"
cat > "$DEST/typst/doc.typ" <<'TYPST'
= Level One Heading
Intro paragraph text for the first section.

== Level Two Heading
Body content here.

=== Level Three Heading
More body content.

==== Level Four Heading
Deeper content.

===== Level Five Heading
Fifth level content.

====== Level Six Heading
Deepest level content.
TYPST
"$TYPST" compile "$DEST/typst/doc.typ" "$DEST/typst/doc.pdf"
echo "typst: $(ls "$DEST/typst"/*.pdf | wc -l | tr -d ' ') PDFs"
echo "Done: generator output in $DEST (contains timestamps, no reproducibility check; source anchoring in script header)"
