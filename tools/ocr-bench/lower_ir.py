# Generate model copies with a lowered IR version for old onnxruntime (originals untouched).
# Models are IR 10 and opsets are still 11/14, which old runtimes support; only the IR version check blocks them.
# ModelProto field 1 ir_version (varint) is the file's first two bytes 08 0A; only that byte is changed here.
# Usage: python3 lower_ir.py <src model dir> <dst dir> <target IR version>
import os
import sys

src_dir, dst_dir, ir = sys.argv[1], sys.argv[2], int(sys.argv[3])
os.makedirs(dst_dir, exist_ok=True)
for name in sorted(os.listdir(src_dir)):
    if not name.endswith(".onnx"):
        continue
    with open(os.path.join(src_dir, name), "rb") as f:
        data = f.read()
    if data[:2] != b"\x08\x0a":
        print("  %s: does not start with ir_version=10 (%s), skipping" % (name, data[:2].hex()))
        continue
    with open(os.path.join(dst_dir, name), "wb") as f:
        f.write(b"\x08" + bytes([ir]) + data[2:])
    print("  %s: IR 10 -> %d" % (name, ir))
