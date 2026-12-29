# testdata

Regression samples for the root package. This file states the rules only;
the concrete inventory (paths + SHA-256) lives in the machine-readable
manifest `testdata/samples.sha256`, per-source license attribution in
NOTICE / ATTRIBUTION.md, and per-sample quirks (passwords, semantics,
regeneration) in the comment of the test that asserts the sample. None of
that is duplicated here.

## Layout

- One subdirectory per format, named by the format (e.g. `pdf/`, `docx/`,
  `xlsb/`, `doc/`, `ppt/`); tests refer to samples by relative path
  `testdata/<format>/...`. A fixture group spanning several formats (e.g.
  encrypted/plaintext twins of DOC and PPT) is split by format and paired
  through the file names.
- Special dirs: `golden/` holds byte-locked wire projections (regenerate via
  `UPDATE_GOLDEN=1`, see `TestGoldenWire`); `onnx/` holds synthetic OCR-reader
  fixtures (regenerate via `tools/gen-onnx-fixtures.py`); `markdown/` holds
  the CommonMark spec text.
- Package-local fixtures live under `internal/<pkg>/testdata` and are
  referenced only by that package's tests (e.g. the XLS decryption twins in
  `internal/xls/testdata`).
- Large comparison corpora are NOT committed (the full pdf.js set, the POI
  test-data tree, readability pages, benchmark corpora): `tools/fetch-*.sh`
  fetch them into a local directory (outside the repo by default) and pin
  integrity via `tools/*.sha256`.

## Sample intake rules

1. License: only samples whose license permits redistribution (ECMA-376
   appendix samples, CommonMark spec, Apache POI test-data, project-authored
   fixtures, ...); record the source and license in NOTICE /
   ATTRIBUTION.md when committing.
2. Naming: `<source-or-scenario>-<feature>.<ext>` (e.g. `pdf-rc4.pdf`,
   `ecma376-styles.docx`); serial samples from one source share the source
   prefix (`poi-*` for Apache POI test-data); project-authored fixtures use
   the `sample-` prefix.
3. Manifest: every committed file under `testdata/` gets a SHA-256 line in
   `testdata/samples.sha256`; `TestSampleManifest` fails on unregistered or
   modified samples and on stale entries. Regenerate after intentional
   sample changes with:
   `sh tools/gen-testdata-manifest.sh`
4. Test locking: commit assertions in the same batch as the samples (at
   least successful parsing + key content), so samples do not merely occupy
   the directory.
5. Generated fixtures that are not byte-reproducible (LibreOffice exports,
   tagged-PDF generators): pin the committed copy via the manifest and record
   the generator and regeneration command in the test comment or NOTICE.
