#!/bin/sh
# Regenerate the committed-sample manifest. Same command documented in
# testdata/README.md.
set -e
cd "$(git rev-parse --show-toplevel)"
git ls-files testdata | grep -v -E '(^|/)(README\.md|samples\.sha256)$' | LC_ALL=C sort | xargs shasum -a 256 > testdata/samples.sha256
