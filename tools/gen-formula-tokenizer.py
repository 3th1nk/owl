#!/usr/bin/env python3
"""从 PP-FormulaNet 的 inference.yml 提取 BPE 词表为 tokenizer.json（Go 侧读取）。

用法: python3 -I tools/gen-formula-tokenizer.py <inference.yml> <输出目录>

输入: PP-FormulaNet(+plus)-*_inference.yml（PaddleX/PaddleOCR 官方模型包侧车，
PostProcess.character_dict.fast_tokenizer_file 为完整 fast tokenizer JSON；
ModelScope 的 RapidAI/RapidDoc v1.0.0 与 HF opendatalab/MinerU-4_models_onnx
的 MFR/pp_formulanet_plus_m/PP-FormulaNet_plus-M_inference.yml 均可，SHA-256
核对见 AGENTS.local.md 公式识别批条目）。

输出: <输出目录>/tokenizer.json —— {"vocab": {token: id}, "added_tokens":
[{id, content, special}]}。识别只需解码方向（id→token→ByteLevel 反向→UTF-8），
merges 不需要，不导出。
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
