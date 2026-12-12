# 生成 IR 版本降低后的模型副本，供旧版 onnxruntime 加载（原文件不动）。
# 模型是 IR 10，算子集仍是 opset 11/14，旧版运行时都支持，拦住的只是 IR 版本号这一项检查。
# ModelProto 的第一个字段 ir_version（字段号 1，varint）就是文件开头两字节 08 0A，这里只改这一个字节。
# 用法：python3 lower_ir.py <源模型目录> <目标目录> <目标 IR 版本>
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
        print("  %s：开头不是 ir_version=10（%s），不处理" % (name, data[:2].hex()))
        continue
    with open(os.path.join(dst_dir, name), "wb") as f:
        f.write(b"\x08" + bytes([ir]) + data[2:])
    print("  %s：IR 10 -> %d" % (name, ir))
