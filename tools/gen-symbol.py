#!/usr/bin/env python3
# Generate internal/pdf/font/base14_symbol.go: encoding tables (code point -> Rune)
# and width tables (code point -> width) for Symbol and ZapfDingbats.
#
# Non-embedded Symbol/ZapfDingbats fonts are special base14 members: encoding is
# not Standard/WinAnsi; owl previously passed Standard straight through and
# produced garbage (poppler has built-in tables and outputs correct symbols).
# Assembled from three data sources:
#   1. pdf.js encodings.js SymbolSetEncoding / ZapfDingbatsEncoding
#      (code point -> glyph name, Apache-2.0)
#   2. pdf.js glyphlist.js getGlyphsUnicode (AGL) +
#      getDingbatsGlyphsUnicode (Dingbats-specific names aNN -> U+27xx, AGL does
#      not contain these) (Apache-2.0)
#   3. pdfminer.six fontmetrics.py FONT_METRICS (Rune -> width, Adobe AFM data;
#      same source as gen-base14.py, AFM copyright notice in base14_widths.go and
#      NOTICE item 13)
# Assembly: code -> glyph name -> Rune -> (character-keyed table) -> width. Both
# are direct code point lookups, not using the Latin rune encoding bridge.
#
# Run (downloads from upstream by default; --src can point to local files):
#   tools/gen-symbol.py [--enc f.js] [--glyphs f.js] [--metrics f.py]
import re
import sys
import urllib.request

BASE = "https://raw.githubusercontent.com"
ENC_URL = f"{BASE}/mozilla/pdf.js/master/src/core/encodings.js"
GLYPHS_URL = f"{BASE}/mozilla/pdf.js/master/src/core/glyphlist.js"
METRICS_URL = f"{BASE}/pdfminer/pdfminer.six/master/pdfminer/fontmetrics.py"
OUT = "internal/pdf/font/base14_symbol.go"

# Self-check values: key runes and widths (Symbol Alpha/alpha; Dingbats a1 and
# official charset 0x6E = a83 = U+25A0 black square).
CHECK = {("symbol", 0x41): 0x0391, ("symbol", 0x61): 0x03B1,  # Alpha / alpha
         ("dingbats", 0x21): 0x2701, ("dingbats", 0x6E): 0x25A0}


def fetch(url, local):
    if local:
        return open(local).read()
    return urllib.request.urlopen(url).read().decode()


def parse_js_string_array(text, name):
    m = re.search(rf"const {name} = \[(.*?)\];", text, re.S)
    if not m:
        sys.exit(f"{name} not found")
    items = re.findall(r'"((?:[^"\\]|\\.)*)"', m.group(1))
    return [s.encode().decode("unicode_escape") for s in items]


def parse_js_lookup(text, factory_name):
    """Table body of getLookupTableFactory(function (t) { t.NAME = 0xNNNN; ... })."""
    m = re.search(rf"const {factory_name} = getLookupTableFactory\(function \(t\) \{{(.*?)\}}\);", text, re.S)
    if not m:
        sys.exit(f"{factory_name} not found")
    table = {}
    for key, val in re.findall(r"t\.([A-Za-z0-9_.]+) = (0x[0-9a-fA-F]+)", m.group(1)):
        table[key] = int(val, 16)
    return table


def main():
    def opt(flag):
        if flag in sys.argv[1:]:
            return sys.argv[1:][sys.argv[1:].index(flag) + 1]
        return None

    enc_text = fetch(ENC_URL, opt("--enc"))
    glyph_text = fetch(GLYPHS_URL, opt("--glyphs"))
    metrics_path = opt("--metrics") or "/tmp/owl-gen-base14-fontmetrics.py"
    if not open(metrics_path, "a+").read(1):
        open(metrics_path, "wb").write(urllib.request.urlopen(METRICS_URL).read())

    agl = parse_js_lookup(glyph_text, "getGlyphsUnicode")
    dingbats_names = parse_js_lookup(glyph_text, "getDingbatsGlyphsUnicode")
    sys.path.insert(0, "/tmp/cff-anat")
    # load fontmetrics.py via importlib (non-identifier file name does not matter)
    import importlib.util
    spec = importlib.util.spec_from_file_location("owl_gen_metrics", metrics_path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    metrics = mod.FONT_METRICS

    def build(jsname, metricname):
        names = parse_js_string_array(enc_text, jsname)
        if len(names) != 256:
            sys.exit(f"{jsname} length {len(names)} != 256")
        enc = [0] * 256
        widths = [0] * 256
        misses = []
        # pdfminer upstream key semantics (measured): Symbol table keys are AGL
        # runes (glyph name name2unicode succeeds); ZapfDingbats table keys are
        # chr(AFM code) (aN names are not in AGL, fall back to code character).
        rune_keys = metricname == "Symbol"
        for code, glyph in enumerate(names):
            if not glyph:
                continue
            cp = agl.get(glyph) or dingbats_names.get(glyph)
            if not cp:
                misses.append((code, glyph))
                continue
            enc[code] = cp
            w = metrics[metricname][1].get(chr(cp if rune_keys else code))
            if w is not None:
                widths[code] = w
        return enc, widths, misses

    symbol_enc, symbol_w, m1 = build("SymbolSetEncoding", "Symbol")
    dingbat_enc, dingbat_w, m2 = build("ZapfDingbatsEncoding", "ZapfDingbats")

    # Dingbats-specific glyph names (aNN) -> Rune: /Differences arrays give glyph
    # names directly (issue15716 [1 /a109 ...]); AGL has no such names, so
    # GlyphNameRune cannot resolve them. Names have no arithmetic relation to code
    # points (a109 is at 0xAB); generate as-is from the pdf.js name table; callers
    # must restrict to ZapfDingbats font context (aNN is also a Type 3 etc. naming
    # convention, global mapping would mismatch).
    dingbats_names = {k: v for k, v in dingbats_names.items()
                      if k.startswith("a") and k[1:].isdigit()}

    for (kind, code), want in CHECK.items():
        table = {"symbol": symbol_enc, "dingbats": dingbat_enc}[kind]
        if table[code] != want:
            sys.exit(f"self-check failed {kind} code {code:#x}: got {table[code]:#06x}, want {want:#06x}")

    lines = []
    lines.append("// Code generated by tools/gen-symbol.py; DO NOT EDIT.")
    lines.append("//")
    lines.append("// Encoding tables (code -> Rune) and width tables (code -> width; 0 = no")
    lines.append("// glyph/metric for that code) for Symbol and ZapfDingbats (the base14 special")
    lines.append("// members). Data assembly: SymbolSetEncoding/ZapfDingbatsEncoding from pdf.js")
    lines.append("// encodings.js and getGlyphsUnicode/getDingbatsGlyphsUnicode from")
    lines.append("// glyphlist.js (both Apache-2.0) -> Adobe AFM widths (pdfminer.six")
    lines.append("// fontmetrics.py; AFM copyright notice in base14_widths.go and NOTICE item")
    lines.append("// 13). Direct code lookup, not the Latin rune encoding bridge.")
    lines.append("package font")
    lines.append("")
    lines.append("var symbolEncoding = [256]rune{")
    for i in range(0, 256, 11):
        lines.append("\t" + ", ".join(f"0x{r:04X}" for r in symbol_enc[i:i + 11]) + ",")
    lines.append("}")
    lines.append("")
    lines.append("var zapfDingbatsEncoding = [256]rune{")
    for i in range(0, 256, 11):
        lines.append("\t" + ", ".join(f"0x{r:04X}" for r in dingbat_enc[i:i + 11]) + ",")
    lines.append("}")
    lines.append("")
    lines.append("var symbolWidths = [256]uint16{")
    for i in range(0, 256, 20):
        lines.append("\t" + ", ".join(str(w) for w in symbol_w[i:i + 20]) + ",")
    lines.append("}")
    lines.append("")
    lines.append("var zapfDingbatsWidths = [256]uint16{")
    for i in range(0, 256, 20):
        lines.append("\t" + ", ".join(str(w) for w in dingbat_w[i:i + 20]) + ",")
    lines.append("}")
    lines.append("")
    lines.append("// dingbatsNames maps Dingbats-specific glyph names (aNN) -> Rune (not in AGL;")
    lines.append("// use only in the ZapfDingbats font context, see buildSimple).")
    lines.append("var dingbatsNames = map[string]rune{")
    for k in sorted(dingbats_names):
        lines.append(f"\t\"{k}\": 0x{dingbats_names[k]:04X},")
    lines.append("}")
    lines.append("")
    open(OUT, "w").write("\n".join(lines))
    n = sum(1 for w in symbol_w if w) + sum(1 for w in dingbat_w if w)
    print(f"{OUT}: miss={len(m1) + len(m2)} {m1 + m2}, {n} width entries, {len(lines)} lines")


if __name__ == "__main__":
    main()
