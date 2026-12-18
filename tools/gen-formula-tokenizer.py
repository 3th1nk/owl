#!/usr/bin/env python3
"""Extract the BPE vocabulary from PP-FormulaNet inference.yml into tokenizer.json (read by Go).

Usage: python3 -I tools/gen-formula-tokenizer.py <inference.yml> <output dir>

Input: PP-FormulaNet(+plus)-*_inference.yml (sidecar in the official PaddleX/PaddleOCR model package;
PostProcess.character_dict.fast_tokenizer_file is the complete fast tokenizer JSON;
both ModelScope RapidAI/RapidDoc v1.0.0 and HF opendatalab/MinerU-4_models_onnx
MFR/pp_formulanet_plus_m/PP-FormulaNet_plus-M_inference.yml work; SHA-256
see docs/models.md).

Output: <output dir>/tokenizer.json -- {"vocab": {token: id}, "added_tokens":
[{id, content, special}]}. Recognition only needs the decode direction
(id->token->ByteLevel reverse->UTF-8); merges are not needed and not exported.
"""

import json
import sys

import yaml


def main() -> None:
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    yml = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
    cd = yml["PostProcess"]["character_dict"]
    ftf = cd["fast_tokenizer_file"]
    out = {
        "vocab": ftf["model"]["vocab"],
        "added_tokens": [
            {
                "id": t["id"],
                "content": t["content"],
                "special": bool(t.get("special", False)),
            }
            for t in ftf["added_tokens"]
        ],
    }
    path = sys.argv[2].rstrip("/") + "/tokenizer.json"
    with open(path, "w", encoding="utf-8") as f:
        json.dump(out, f, ensure_ascii=False)
    ids = sorted(out["vocab"].values())
    print(f"written: {path} vocab {len(ids)} (id {ids[0]}..{ids[-1]}) "
          f"added {len(out['added_tokens'])}")


if __name__ == "__main__":
    main()
