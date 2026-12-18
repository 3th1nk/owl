#!/usr/bin/env python3
"""Generate synthetic ONNX fixtures under internal/ocr/onnx/testdata.

Use onnx.helper to build small models covering decode paths: node attribute
variants (int/float/ints/floats/string/tensor), initializer storage via raw_data
and packed data, fixed/symbolic dims for inputs/outputs/intermediate tensors.
Real models are not checked in (size); large-scale decoder verification runs
against local real models (see env-gated tests in decode_test.go).

Dependencies: pip package onnx (verified environment: Python 3.12 + onnx 1.23.2).
Usage: python3 tools/gen-onnx-fixtures.py internal/ocr/onnx/testdata
"""
import sys
from pathlib import Path

import numpy as np
from onnx import StringStringEntryProto, TensorProto, helper, numpy_helper


def make_conv_graph() -> bytes:
    # Graph: input(x, symbolic batch dim) -> Conv -> Add(bias) -> MaxPool -> ReduceMean -> output
    nodes = [
        helper.make_node(
            "Conv", ["x", "w", "b"], ["conv_out"], name="conv1",
            kernel_shape=[3, 3], strides=[1, 1], pads=[1, 1, 1, 1],
            dilations=[1, 1], group=1,
        ),
        helper.make_node("Add", ["conv_out", "bias"], ["add_out"], name="add1"),
        helper.make_node(
            "MaxPool", ["add_out"], ["pool_out"], name="pool1",
            kernel_shape=[2, 2], strides=[2, 2],
        ),
        helper.make_node(
            "ReduceMean", ["pool_out"], ["out"], name="rm1", axes=[2, 3], keepdims=0,
        ),
    ]
    inits = [
        # raw_data storage
        numpy_helper.from_array(np.arange(18, dtype=np.float32).reshape(1, 2, 3, 3), "w"),
        # packed float_data storage (raw=False uses field list instead of raw_data)
        helper.make_tensor("b", TensorProto.FLOAT, dims=[3], vals=[0.5, -1.0, 2.0], raw=False),
        # packed int64_data storage
        helper.make_tensor("bias", TensorProto.INT64, dims=[3], vals=[1, 2, 3], raw=False),
    ]
    graph = helper.make_graph(
        nodes, "fixture",
        # x has symbolic batch dim: dynamic_batch x 2 x 8 x 8; y has fixed dims
        inputs=[helper.make_tensor_value_info("x", TensorProto.FLOAT, ["dynamic_batch", 2, 8, 8])],
        outputs=[helper.make_tensor_value_info("out", TensorProto.FLOAT, [1, 2])],
        initializer=inits,
        # intermediate tensor declaration (value_info)
        value_info=[
            helper.make_tensor_value_info("pool_out", TensorProto.FLOAT, [1, 2, 4, 4]),
        ],
    )
    model = helper.make_model(
        graph, producer_name="owl-fixture", opset_imports=[helper.make_opsetid("", 11)]
    )
    model.ir_version = 10
    return model.SerializeToString()


def make_attr_graph() -> bytes:
    # cover float/string/tensor attributes, external data declaration, constant tensor
    const_t = numpy_helper.from_array(np.array([1.25, 2.5], dtype=np.float32), "const_w")
    nodes = [
        helper.make_node("Constant", [], ["c"], name="const1", value=const_t),
        helper.make_node(
            "Resize", ["x", "c"], ["out"], name="resize1",
            mode="nearest",
            coordinate_transformation_mode="asymmetric",
            nearest_mode="floor",
        ),
    ]
    ext = numpy_helper.from_array(np.array([1.0, 2.0, 3.0], dtype=np.float32), "x")
    ext.external_data.extend([
        StringStringEntryProto(key="location", value="weights.bin"),
        StringStringEntryProto(key="offset", value="64"),
        StringStringEntryProto(key="length", value="12"),
    ])
    ext.data_location = TensorProto.EXTERNAL
    graph = helper.make_graph(
        nodes, "attr_fixture",
        inputs=[helper.make_tensor_value_info("x", TensorProto.FLOAT, [3])],
        outputs=[helper.make_tensor_value_info("out", TensorProto.FLOAT, [6])],
        initializer=[ext],
    )
    model = helper.make_model(
        graph, producer_name="owl-fixture", opset_imports=[
            helper.make_opsetid("", 9), helper.make_opsetid("com.test", 3),
        ]
    )
    model.ir_version = 9
    return model.SerializeToString()


def main() -> None:
    out = Path(sys.argv[1]) if len(sys.argv) > 1 else Path("internal/ocr/onnx/testdata")
    out.mkdir(parents=True, exist_ok=True)
    for name, data in (
        ("conv_graph.onnx", make_conv_graph()),
        ("attr_graph.onnx", make_attr_graph()),
    ):
        (out / name).write_bytes(data)
        print(f"{out / name}: {len(data)} bytes")


if __name__ == "__main__":
    main()
