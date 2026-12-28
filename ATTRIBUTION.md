# ATTRIBUTION — Bundled Data File Registry

Every data file distributed with owl (Apache-2.0): source, license and SHA-256.
Code port provenance and licenses are recorded in [NOTICE](NOTICE); Go module
dependencies are listed in go.mod (all licenses must be in this project's
dependency allowlist).
This file is maintained manually from registration data; regenerate SHA-256
values with:

    shasum -a 256 internal/pdf/font/cmaps.bin ocr/weights/* testdata/pdf/* testdata/docx/* \
      testdata/pptx/* testdata/xlsx/* testdata/markdown/* testdata/csv/* \
      testdata/txt/* testdata/html/*/*.html testdata/html/*/*.json

## Runtime Data

| File | Source and derivation | License | SHA-256 |
|---|---|---|---|
| `internal/pdf/font/cmaps.bin` | adobe-type-tools/cmap-resources (GBK-EUC-H, 90ms-RKSJ-H, UniGB/UniJIS-UCS2-H, etc.) derived by `tools/gen-cmaps.py` into embedded code→CID / CID→Unicode tables (NOTICE item 6) | BSD-3-Clause; embedded Adobe copyright notice | `4cc96c63497eb5777dc6dc32d398d4b478d7388e64e3ebbd9f6223900257f6ba` |
| `ocr/weights/det.onnx` | PaddleOCR official PP-OCRv6 text detection small weights (Apache-2.0), ONNX version exported by RapidAI/RapidOCR v3.10.0 (ModelScope distribution; SHA-256 matches its `default_models.yaml` manifest) (NOTICE item 11) | Apache-2.0 | `090f04abcd9d9a7498bc4ebf677e4cb9bdce1fe4197ddb7e529f1ef44e1ff94f` |
| `ocr/weights/rec.onnx` | PaddleOCR official PP-OCRv6 text recognition small weights (Apache-2.0), same source as above | Apache-2.0 | `6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884` |
| `ocr/weights/cls.onnx` | PaddleOCR official ch_PP-LCNet_x1_0 text-line orientation classifier weights (Apache-2.0), same source as above | Apache-2.0 | `7d3c02ef6c7da8ae08b4347cc7695b2081aae68c325d64375724ecf39c99e743` |
| `ocr/weights/dict.txt` | PP-OCRv6 recognition dictionary (PaddleOCR official `ppocrv6_dict.txt`, distributed via the RapidOCR paddle directory) | Apache-2.0 | `b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d` |
| `ocr/weights/table.onnx` | PaddleOCR official SLANet-plus table structure recognition weights (Apache-2.0), ONNX version distributed by ModelScope RapidAI/RapidTable v2.0.0 (SHA-256 matches its `default_models.yaml` manifest); the structure token vocabulary (48 tokens) is distributed in the model metadata character key and read at runtime | Apache-2.0 | `d57a942af6a2f57d6a4a0372573c696a2379bf5857c45e2ac69993f3b334514b` |
| `internal/pdf/font/base14_widths.go` | Adobe Core 14 AFM character widths (official AFM files) converted via pdfminer.six `fontmetrics.py` and derived by `tools/gen-base14.py` into a built-in rune→width table (NOTICE item 13; AFM license text preserved in the generated file header) | AFM data under Adobe copyright notice (text in generated header); pdfminer.six is MIT | `c7735c92006c8e57fccaad8055866e5759d7c3a92d8c968d113046f1de0196d4` |
| `internal/pdf/font/base14_symbol.go` | Symbol/ZapfDingbats encoding tables and direct code-point width table: pdf.js `encodings.js` (SymbolSetEncoding/ZapfDingbatsEncoding) + pdf.js `glyphlist.js` (AGL and Dingbats-specific aNN→U+27xx names) + Adobe AFM widths (pdfminer.six conversion), derived by `tools/gen-symbol.py` (NOTICE item 13) | pdf.js is Apache-2.0; AFM data under Adobe copyright notice; pdfminer.six is MIT | `f4a14e335f636d88f7ff97160c402069b2584907707baafcad6510ecc0c53a30` |
| `internal/pdf/font/cff_expert.go` | CFF predefined Expert charset, ExpertSubset charset, and Expert encoding glyph-name tables: pdf.js `charsets.js` / `encodings.js` (Adobe Technical Note #5176 appendix tables) | Apache-2.0 | `9f0d767d4356ada74bd3e8dab75b23df4086f41df58d9d23145bf37792ec8b57` |

## Brand Assets (docs/assets/)

| File | Source | License | SHA-256 |
|---|---|---|---|
| `lockup-horizontal.svg` | Original vector design for this project (brand identity v1.0, owl wordmark, not derived from the Go Gopher) | Project-owned | `1744263e679997970bbbb08a2c015f3ab614ea5733b055ef16a22a5c138512a0` |
| `lockup-vertical.svg` | Same as above | Project-owned | `cbd87bdc6b3bc21d93a743eb1d59e4d293476e230ae34908538ef66eb643d2a7` |
| `lockup-horizontal.png` | Same as above (re-rendered 1320×392 from the revised SVG with rsvg-convert; README header image) | Project-owned | `b49c3247f5066fbe16aaa2521439b22723a684de1da6a8bb52072e07355f117c` |
| `mark-color.svg` | Same as above | Project-owned | `8adc8d490f17ff4f371f8245d2b5f9ca92c0f8f568d0c3ffe872ad3dde75d9f3` |
| `mark-mono.svg` | Same as above | Project-owned | `b643818d6dc4d094155217da229476b3985ccdac99f68d47114be5a46a51938f` |
| `mark-reverse.svg` | Same as above | Project-owned | `9d9e8823f77b515229ff10ef3ce8b09860edc85b7e39e84b5770c87642572fe9` |
| `mark-512.png` | Same as above (512 px transparent raster export) | Project-owned | `a080e2e7a8b70e3c69adc79fb8fc871416be7facf67ccd8e863d89193a4efcc4` |

Usage rules: [docs/assets/README.md](docs/assets/README.md).

## Test Samples (testdata/)

### PDF (testdata/pdf/)

| File | Source | License | SHA-256 |
|---|---|---|---|
| `pdf-rc4.pdf` | Generated by this project with pypdf (MIT): RC4-128 encryption regression sample | Project-owned | `e4b9250dd311feba35ff7e9126570b77d6242bb6007b8d3b6807d2ac850da620` |
| `pdf-aes.pdf` | Generated by this project with pypdf (MIT): AES-128 encryption regression sample | Project-owned | `8d1f81db05dab0d7abf195bad5995f2aedf57de0949b2e6266c90e051e5bf90a` |
| `pdf-crypt-filters.pdf` | pdf.js test/pdfs `crypt_filters.pdf` (/Crypt filter combined with named crypt filters) | Apache-2.0 | `19e6370432a3f4edb77900afb3e8d8d6a71344fe0912854781c391a506668d0a` |
| `pdf-shortkey-rc4-1.pdf` | pdf.js test/pdfs `issue19484_1.pdf` (R=4/V=4, 40-bit short-key RC4) | Apache-2.0 | `0f020604762fe289eaed602bfb5f4e3d921fb04ffc0fd61ec5423933a03f1948` |
| `pdf-shortkey-rc4-2.pdf` | pdf.js test/pdfs `issue19484_2.pdf` (same family, 48-bit variant) | Apache-2.0 | `247215f0ca711ec552289c3076cc7ee38f117c3e0d9c83bfc136ff99f2627216` |
| `pdfjs-issue10175-base14.pdf` | pdf.js test/pdfs `issue10175.pdf` (non-embedded base14 heading + embedded Type1C charset violation body; base14 width fallback regression sample) | Apache-2.0 | `c9855ae258cde8aa5091026c445ba0b5bf0ac2a5f78c11383eadbb4cf59a8693` |

### OOXML (testdata/docx, pptx, xlsx/)

| File | Source | License | SHA-256 |
|---|---|---|---|
| `docx/poi-55733.docx` | Apache POI test-data | Apache-2.0 | `b5c30080ffe667ef27414302ffd3ccd01ef1c85d4a5a459761b9c82c3421a4e0` |
| `docx/poi-60341.docx` | Apache POI test-data | Apache-2.0 | `56147fba379742c9b73e98787ff171c7ed37b038e623ed26749dab6b90a009ab` |
| `docx/poi-table.docx` | Apache POI test-data (Bug66263 SDT row) | Apache-2.0 | `2d3aedaf149375071e54c10a898c1900b343fb22a7b2db9261a32b1452ed7737` |
| `pptx/poi-49386-null-dates.pptx` | Apache POI test-data | Apache-2.0 | `64ef06e6d3869a8eea90ea28ddf35f20ff59578d09d04611343f32aa56ac196e` |
| `pptx/poi-picture-transparency.pptx` | Apache POI test-data | Apache-2.0 | `0ce76411a6e2fe3a5b8acf42722b973131a91b93cb5c3118a5a9c481b063e386` |
| `xlsx/poi-59021.xlsx` | Apache POI test-data | Apache-2.0 | `997e89569a755137fe27ada119ab2850ed88b7ec1d2592e613567c3ad562de46` |
| `xlsx/poi-jdbc.xlsx` | Apache POI test-data | Apache-2.0 | `dc5ab675789c7a8e4381f6f805879c9d56f4ec184ca38dd5fbd4b1125e388ebb` |

### HTML (testdata/html/)

| File | Source | License | SHA-256 |
|---|---|---|---|
| `005-unescape-html-entities/source.html` | mozilla/readability test-pages | Apache-2.0 | `9f7844f28df16128ac734a31ce2c141955e23d79c137097916850fe833a60be2` |
| `005-unescape-html-entities/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `39bc8d0679f5c6139905e5c1a92722869dde8b68a0f615501351439e1846c51e` |
| `style-tags-removal/source.html` | mozilla/readability test-pages | Apache-2.0 | `80ef5d20f8c9e2bf71562eb1b61ddcd27895869dceca7d4d73202b8f0058a5fb` |
| `style-tags-removal/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `f1e3aab8eb50c9208a52fa2564b68b916a50014dc870b785d1d111509efdd333` |
| `title-en-dash/source.html` | mozilla/readability test-pages | Apache-2.0 | `99cf60410a74f8cdc1cb3288640514a8dbab37532c3e253c18a6b9f95cbfccfe` |
| `title-en-dash/expected-metadata.json` | mozilla/readability test-pages | Apache-2.0 | `ad9a90254fdc506202d411c16e1ef57c0e17eca7214113fbf20a51db1de08370` |

### Markdown / CSV / TXT

| File | Source | License | SHA-256 |
|---|---|---|---|
| `markdown/commonmark-spec.txt` | commonmark/commonmark-spec spec.txt (authoritative text, 652 examples) | CC-BY-SA 4.0 | `695b4b2137292a32ab2bf1f009fc0ff2097687c7a8ce0b1b2ffebbd87caaccad` |
| `csv/rfc4180-sample.csv` | Hand-crafted by this project (RFC 4180 quoting semantics) | Project-owned | `d005b579756d729588f0168b0442bdc5362a1635313a4c398bdd3959d11461b7` |
| `txt/sample-zh.txt` | Hand-crafted by this project (Chinese paragraphs) | Project-owned | `a066d618acfed742c0b566a2baff22e508c46898771fd0cf6224fdb9d3738f95` |

## Data Not Distributed With the Library

Full comparison corpora are not committed (kept in local temporary directories;
fetch scripts and SHA-256 manifests live in `tools/`): pdf.js full 1127 PDFs
(tools/fetch-pdf-corpus.sh), Apache POI test-data 582 files
(tools/fetch-ooxml-corpus.sh), mozilla/readability 130 pages
(tools/fetch-readability-pages.sh), OmniDocBench dataset
(tools/fetch-omnidocbench.sh, requires OpenDataLab account). Licenses are those
listed for the corresponding sources above.
