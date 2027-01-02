# 第三方代码与许可证归属

本文件登记 `subsystem/selenode_runtime/cpp` 下仍然以**第三方代码**身份存在的组件（随仓库分发的
小型库与运行期依赖），以及发布包必须随附的许可证义务。

推理内核（`cpp/kernel`）与图像引擎（`cpp/image`）已经是本项目自身的源码：它们不再跟随
任何外部仓库、不再保留外部目录结构、也不再与外部版本做同步。二者的 MIT 版权行与许可证
全文仍按 MIT 要求保留在 `subsystem/assets_embed/assets/licenses/`（`llama.cpp.LICENSE.txt`、`stable-diffusion.cpp.LICENSE.txt`），
修改与分发均按 MIT 处理。

`qwen4` 推理实现（原独立引擎 `strata`）同理：内核源码在 `cpp/kernel/src/`（含其 fork 的
ggml 与第三方小库），算子与宿主入口在 `cpp/operator/src/`，公开头文件在
`cpp/include/kernel/` 与 `cpp/include/operator/`。独立目录与独立构建已删除，只保留
这份实现；其 MIT 版权行与许可证全文保留在 `subsystem/assets_embed/assets/licenses/strata.LICENSE.txt`（`Copyright (c) 2026
Niko1221 and the Strata contributors`）。

许可证全文见同资源域下的 `*.LICENSE.txt`，项目自身许可证为同目录 `LICENSE`。

## 1. 随仓库分发、编译进产物的第三方代码

| 组件 | 许可证 | 在项目中的位置与用途 |
|---|---|---|
| nlohmann/json | MIT（`nlohmann-json.LICENSE.txt`） | `cpp/nlohmann/`，各库的 JSON 编解码 |
| cpp-httplib | MIT（`cpp-httplib.LICENSE.txt`） | `cpp/httplib/`，媒体层的 HTTP 下载；关闭 OpenSSL / zlib 依赖，只保留明文客户端 |
| stb_image / stb_image_write / stb_image_resize | MIT / Public Domain 双许可（`stb.LICENSE.txt`） | `cpp/stb/`，图片解码、编码与缩放（`media/src/stb_impl.cpp` 定义实现宏） |
| libwebp | BSD-3-Clause（`libwebp.LICENSE.txt`） | `cpp/webp/`，动态 WebP（ANMF）解码；`webp` + `webpdemux` 静态链接进 `selenode_media`，只启用解码与 demux，不构建工具 |
| oniguruma | BSD-2-Clause（`oniguruma.LICENSE.txt`） | `cpp/image/support/oniguruma/`，条件模板的内联语法解析 |
| utf8proc | MIT（`utf8proc.LICENSE.txt`） | `cpp/image/support/utf8proc/`，Unicode 规范化 |
| zip / miniz | MIT（`zip.LICENSE.txt`）/ public domain（`miniz.LICENSE.txt`） | `cpp/image/support/`，zip 读写（safetensors 等） |
| darts-clone | BSD-3-Clause（`darts-clone.LICENSE.txt`） | `cpp/image/support/darts.h`，分词双数组 trie |
| yyjson | MIT（`yyjson.LICENSE.txt`） | `cpp/model/music/yyjson/`，音乐请求 JSON 编解码 |
| ggml（llama.cpp 及 Agention fork） | MIT（`llama.cpp.LICENSE.txt`） | `cpp/include/kernel/quant/`：`snk-quant-common.h`（i-quant 块布局与码本，源出 llama.cpp `3cf03257`）与 `ggml-common-tq.h`（APR trellis 格式，源出 agentionai/llama.cpp `073bc9e68`）；qwen4 内核的量化块定义全部来自这两个头文件 |
| gufo / libstrix（gfx11 路由 GEMM 与工作组屏障） | MIT（见 `cpp/operator/src/prefill/NOTICE.md`） | `cpp/operator/src/prefill/`，由上游 kernel 改写的路由专家 GEMM 与屏障实现 |

## 2. 运行期依赖（不编译进仓库）

| 依赖 | 许可证 | 说明 |
|---|---|---|
| CUDA Runtime / cuBLAS / nvJitLink | NVIDIA EULA | 由 `lunar_build/runtime-kernel.ps1` 从本机 CUDA Toolkit 复制到 `local_data/engine`；仅作为 CUDA 后端的运行库 |
| FFmpeg / FFprobe | LGPL-2.1-or-later（本项目自编译，未启用 GPL / nonfree） | 随包分发独立可执行文件 `local_data/engine/ffmpeg/{ffmpeg,ffprobe}.exe`；媒体层通过子进程调用（`media/src/ffmpeg.cpp`），**不与任何本项目 DLL 链接**。PATH 优先，缺失时回落到该目录。构建见 `lunar_build/runtime-ffmpeg.ps1`（禁用全部 GPL 组件与 x86 汇编，PNG 所需 zlib 静态并入；HTTPS 由 Windows SChannel 提供，不引入 OpenSSL/GnuTLS）。许可证与源码获取说明见 `local_data/engine/ffmpeg/` 下的 `COPYING.LGPLv2.1` / `COPYING.LGPLv3` / `LICENSE.md` / `SOURCE.txt` |
| 7-Zip / 7z.dll | GNU LGPL-2.1-or-later（含 unRAR license restriction 与 BSD 组件） | 随包或 ModelScope 模型仓库部署独立程序 `local_data/engine/7zip/{7z.exe,7z.dll}`；版本管理器通过子进程调用 7z 做分卷校验、解压与打包（`archive.go`），**不与任何本项目 DLL 链接**。许可证与说明见 `local_data/engine/7zip/` 下的 `License.txt` / `readme.txt` / `History.txt`；内嵌副本为 `7zip.LICENSE.txt` |
| zlib | zlib License（`zlib.LICENSE.txt`） | 仅静态链接进随包 `ffmpeg.exe` / `ffprobe.exe`（PNG 编解码所需），不进入 `selenode_runtime.dll` |

## 3. 许可证分发义务与落地

### MIT / BSD / zlib

保留版权声明、许可证文本与免责声明即可，不要求公开本项目源码。上述全文与项目 `LICENSE` 位于 `subsystem/assets_embed/assets/licenses/`，由统一资源模块**仅**编入版本管理器二进制；版本管理器通过内嵌的 `/licenses/` 端点与前端「开源许可」页面（渲染与查看全文）提供只读访问，主程序不再内嵌或暴露许可证；不再作为独立 `licenses/` 文件打进发布包。修改 libwebp 源码时
必须保留修改声明；当前未修改。

### LGPL（FFmpeg）

1. **本项目只以子进程方式调用** `ffmpeg.exe` / `ffprobe.exe`，没有把 libav* 链接进
   `selenode_runtime.dll`。这属于独立程序的聚合分发，不触发「让专有程序可重新链接」的义务。
2. 仍须履行的 LGPL 义务：
   - 随包提供 LGPL 许可证全文（`engine/ffmpeg/COPYING.LGPLv2.1`、`COPYING.LGPLv3`）与版权声明；
   - 提供对应源码的可获取方式：`engine/ffmpeg/SOURCE.txt` 记录固定版本、官方源码地址与 SHA256，
     并在内嵌许可证资源（`subsystem/assets_embed/assets/licenses/`）中保留 `ffmpeg.LICENSE.txt`、`ffmpeg.LGPLv3.txt` 与本文档；
   - 不得移除上游版权与许可证声明。
3. 如果将来改为**静态链接** libav* 到本项目 DLL，LGPL 会额外要求用户能够用修改后的
   FFmpeg 重新链接该 DLL（提供目标文件或改用动态 DLL）。当前实现明确不采用该方式。
4. `--enable-gpl`、`--enable-nonfree` 与 GPL 外部库（x264/x265 等）一律不启用；发布脚本
   （`lunar_build/runtime-ffmpeg.ps1`）就是唯一构建入口。

### LGPL（7-Zip）

1. **本项目只以子进程方式调用** `7z.exe` / `7z.dll`，没有链接进 `selenode_runtime.dll` 或版本管理器二进制；版本管理器只负责分卷校验、解压与打包。
2. 随分发目录保留 `local_data/engine/7zip/License.txt`、`readme.txt` 与 `History.txt`，并在内嵌许可证资源中保留 `7zip.LICENSE.txt`；不得移除上游版权与许可证声明。
3. Gitee 不承载引擎运行组件；7-Zip 运行文件位于 `local_data/engine/7zip/`，由 ModelScope 模型仓库分发或随完整包本地分发。

## 4. 自查

1. 新增任何第三方代码：先在本表登记许可证与使用范围，再把许可证全文放进
   `subsystem/assets_embed/assets/licenses/`，并运行 `assets_embed` 测试确认已编入且仅编入版本管理器二进制。
2. 只登记实际编译/链接的部分；未使用的示例、脚本、模型不入库也不登记。
3. 新增任何 FFmpeg 能力前先检查是否会引入 GPL 组件；需要 GPL 能力时停止并入并改用独立进程的
   GPL 发行版，不在本包内启用。
