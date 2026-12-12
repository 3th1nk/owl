# 从 stdin 的 PyPI 发布 JSON 里挑出与目标平台匹配的轮子 URL，打印到 stdout（仅标准库，不联网）。
# 用法：python3 pick_wheel.py <pyver，如 310> <native: 1=平台相关轮子 0=纯 Python 轮子>
import json
import re
import sys

pyver, native = sys.argv[1], sys.argv[2] == "1"
# 目标 ABI：Python 3.7 是 cp37m（带 pymalloc 标志），3.8 起不带。版本号按数值比较（"310" 不能当字符串比）。
abi = "cp%sm" % pyver if int(pyver) < 38 else "cp%s" % pyver
MAX_GLIBC = (2, 17)  # 只接受 manylinux2014 及更低的轮子（配合 ort_env.sh 装 onnxruntime 1.16.3），更新的 glibc 上也能运行


def glibc_of(platform):
    m = re.search(r"manylinux_(\d+)_(\d+)", platform)
    if m:
        return (int(m.group(1)), int(m.group(2)))
    return {"manylinux1_x86_64": (2, 5), "manylinux2010_x86_64": (2, 12), "manylinux2014_x86_64": (2, 17)}.get(platform)


for f in json.load(sys.stdin)["urls"]:
    name = f["filename"]
    if not name.endswith(".whl"):
        continue
    py, abitag, platform = name[:-4].split("-")[-3:]
    if not native:  # 纯 Python 轮子：标签三段分别是 py3 或 py2.py3、none、any
        if py in ("py3", "py2.py3") and abitag == "none" and platform == "any":
            print(f["url"])
            break
        continue
    g = glibc_of(platform)
    if py == "cp" + pyver and abitag == abi and g and g <= MAX_GLIBC and "x86_64" in platform:
        print(f["url"])
        break
