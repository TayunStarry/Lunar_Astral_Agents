# 第三方归属声明（prompt 专家内核）

本目录的 prompt 专家内核改编自两个 MIT 项目，MIT 要求随代码保留下列声明。改动与分发按 MIT 处理，
许可证全文与登记见 `subsystem/assets_embed/assets/licenses/`（`llama.cpp.LICENSE.txt`、`PROVENANCE.md`）。

## gufo (gufo contributors), MIT

Strata 从 gufo（https://github.com/gufo-org/gufo）改编了 gfx11 的 routed-expert GEMM 内核：

- `moe_f16_kq.cu` 与 `moe_f16_common.cuh`：gufo 97b8645f，`src/models/qwen38_flash_next/kernels/rocm/kernels.hip.cpp`
  （RoutedF16GEMMKernel 及其辅助函数）。
- `moe_p1a.cu`（`SNK_PF_P1A`，gfx1151 的 prompt 专家）：gufo 07e1191f36885c144b34566aac8eaa9777d8fa78，同一文件
  （RoutedPairF16Kernel、RoutedDownF16Kernel 及其辅助函数）。

Copyright (c) 2026 gufo contributors.

## libstrix (asf0), MIT

`moe_fused_iq.cu`（gfx1151 融合 prompt 专家）里的 workgroup barrier 与显式 LDS 等待，取自 asf0 的
libstrix（https://github.com/asf0/libstrix）中 `barrier()` 的思路与写法。

Copyright (c) asf0 and the libstrix contributors.
