# Pick a wheel URL matching the target platform from PyPI release JSON on stdin, print to stdout (stdlib only, no network).
# Usage: python3 pick_wheel.py <pyver, e.g. 310> <native: 1=platform-specific wheel 0=pure-Python wheel>
import json
import re
import sys

pyver, native = sys.argv[1], sys.argv[2] == "1"
# Target ABI: Python 3.7 is cp37m (with pymalloc flag), 3.8+ has no suffix. Compare versions numerically ("310" cannot compare as a string).
abi = "cp%sm" % pyver if int(pyver) < 38 else "cp%s" % pyver
MAX_GLIBC = (2, 17)  # accept only manylinux2014 or lower wheels (for onnxruntime 1.16.3 in ort_env.sh); they also run on newer glibc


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
    if not native:  # pure-Python wheels: the three tags are py3 or py2.py3, none, any
        if py in ("py3", "py2.py3") and abitag == "none" and platform == "any":
            print(f["url"])
            break
        continue
    g = glibc_of(platform)
    if py == "cp" + pyver and abitag == abi and g and g <= MAX_GLIBC and "x86_64" in platform:
        print(f["url"])
        break
