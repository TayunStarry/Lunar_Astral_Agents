// spleeter.cpp —— Spleeter 2stems 的 SN 内核实现。
//
// 图结构与权重布局见 spleeter.h；这里只做三件事：
//   1. 从 F16 GGUF 装载 48×2 个权重张量；
//   2. 按固定 chunk 形状建一次静态图（conv_2d_direct 隐式 GEMM，不落 im2col）；
//   3. 每块把幅度谱写进输入张量，算完取回两个 stem 的幅度估计。
//
// 编码器的 BatchNorm 不折叠：跳连取的是卷积原始输出（BN 之前），所以卷积层对
// 外提供两份结果——原始输出给跳连，仿射 + LeakyReLU 之后继续往下走。
// 转置卷积走 sn_conv_transpose_2d_p0（输出 2W+3），再按 TF SAME 的裁剪量
// 左 1 / 右 2 取 view 并 cont；编码器 stride 2 的 SAME 填充同样是 1/2。
#include "spleeter.h"

#include "selenode_backend.h"
#include "selenode_gguf.h"
#include "selenode_kernel.h"
#include "foundation/cpu_threads.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

#ifdef _WIN32
#include <windows.h>
#else
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
#endif

namespace selenode_audio {
namespace {

const int kEncCh[7]  = { 2, 16, 32, 64, 128, 256, 512 };
const int kDecIn[6]  = { 512, 512, 256, 128, 64, 32 };
const int kDecOut[6] = { 256, 128, 64, 32, 16, 1 };
const int kSkipOf[6] = { -1, 4, 3, 2, 1, 0 };  // dec.j 拼接的编码器层号

struct EncLayer {
    struct sn_tensor * w = nullptr;
    struct sn_tensor * b = nullptr;
    struct sn_tensor * s = nullptr;  // BN 仿射（conv5 没有 BN，为 nullptr）
    struct sn_tensor * t = nullptr;
};

struct DecLayer {
    struct sn_tensor * w = nullptr;
    struct sn_tensor * b = nullptr;
    struct sn_tensor * s = nullptr;
    struct sn_tensor * t = nullptr;
};

struct Stem {
    EncLayer enc[6];
    DecLayer dec[6];
    struct sn_tensor * out_w = nullptr;
    struct sn_tensor * out_b = nullptr;
    struct sn_tensor * graph_out = nullptr;
};

// 文件映射：GGUF 读取器只给偏移，权重数据直接从映射拷进后端缓冲。
struct MappedFile {
    const uint8_t * data = nullptr;
    size_t          size = 0;
#ifdef _WIN32
    HANDLE fh = INVALID_HANDLE_VALUE;
    HANDLE mh = nullptr;
#else
    int fd = -1;
#endif

    bool open(const char * path) {
#ifdef _WIN32
        fh = CreateFileA(path, GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL,
                         nullptr);
        if (fh == INVALID_HANDLE_VALUE) {
            return false;
        }
        LARGE_INTEGER li;
        if (!GetFileSizeEx(fh, &li)) {
            return false;
        }
        size = (size_t) li.QuadPart;
        mh   = CreateFileMappingA(fh, nullptr, PAGE_READONLY, 0, 0, nullptr);
        if (!mh) {
            return false;
        }
        data = (const uint8_t *) MapViewOfFile(mh, FILE_MAP_READ, 0, 0, 0);
        return data != nullptr;
#else
        fd = ::open(path, O_RDONLY);
        if (fd < 0) {
            return false;
        }
        struct stat sb;
        if (fstat(fd, &sb) != 0) {
            return false;
        }
        size = (size_t) sb.st_size;
        void * p = mmap(nullptr, size, PROT_READ, MAP_PRIVATE, fd, 0);
        if (p == MAP_FAILED) {
            return false;
        }
        data = (const uint8_t *) p;
        return true;
#endif
    }

    void close() {
#ifdef _WIN32
        if (data) {
            UnmapViewOfFile(data);
        }
        if (mh) {
            CloseHandle(mh);
        }
        if (fh != INVALID_HANDLE_VALUE) {
            CloseHandle(fh);
        }
        fh = INVALID_HANDLE_VALUE;
        mh = nullptr;
#else
        if (data) {
            munmap((void *) data, size);
        }
        if (fd >= 0) {
            ::close(fd);
        }
        fd = -1;
#endif
        data = nullptr;
        size = 0;
    }
};

// 独立 CPU 后端（不经 GPU 探测），线程数由装载参数给定。
sn_backend_t cpu_backend_new(int n_threads) {
    sn_backend_load_all();
    sn_backend_dev_t dev = sn_backend_dev_by_type(SN_BACKEND_DEVICE_TYPE_CPU);
    sn_backend_t     cpu = dev ? sn_backend_dev_init(dev, nullptr) : nullptr;
    if (!cpu) {
        cpu = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
    }
    if (!cpu) {
        return nullptr;
    }
    sn_backend_dev_t dev2 = sn_backend_get_device(cpu);
    sn_backend_reg_t reg  = dev2 ? sn_backend_dev_backend_reg(dev2) : nullptr;
    if (reg) {
        auto set_fn = (sn_backend_set_n_threads_t) sn_backend_reg_get_proc_address(reg,
                                                                                   "sn_backend_set_n_threads");
        if (set_fn) {
            set_fn(cpu, n_threads);
        }
    }
    return cpu;
}

struct sn_tensor * add_channel_bias(sn_context * ctx, sn_tensor * x, sn_tensor * v) {
    sn_tensor * b = sn_reshape_4d(ctx, v, 1, 1, v->ne[0], 1);
    return sn_add(ctx, x, b);
}

// 5x5 / stride 2 / SAME：先按 TF 的左 1 右 2 补零，再补零卷积。
// *skip 返回 BN 之前的卷积输出（解码器跳连用），返回值是往下走的激活。
struct sn_tensor * enc_conv(sn_context * ctx, sn_tensor * x, const EncLayer & l, sn_tensor ** skip) {
    struct sn_tensor * p = sn_pad_ext(ctx, x, 1, 2, 1, 2, 0, 0, 0, 0);
    struct sn_tensor * y = sn_conv_2d_direct(ctx, l.w, p, 2, 2, 0, 0, 1, 1);
    y                    = add_channel_bias(ctx, y, l.b);
    *skip                = y;
    if (l.s != nullptr) {
        struct sn_tensor * s = sn_reshape_4d(ctx, l.s, 1, 1, l.s->ne[0], 1);
        struct sn_tensor * t = sn_reshape_4d(ctx, l.t, 1, 1, l.t->ne[0], 1);
        y                    = sn_add(ctx, sn_mul(ctx, y, s), t);
        y                    = sn_leaky_relu(ctx, y, 0.2f, false);
    }
    return y;
}

// ConvTranspose 5x5 / stride 2 → 裁回 2W → bias → ReLU → BN 仿射
struct sn_tensor * dec_deconv(sn_context * ctx, sn_tensor * x, const DecLayer & l, int oc) {
    struct sn_tensor * y = sn_conv_transpose_2d_p0(ctx, l.w, x, 2);
    struct sn_tensor * c =
        sn_view_4d(ctx, y, y->ne[0] - 3, y->ne[1] - 3, y->ne[2], y->ne[3], y->nb[1], y->nb[2], y->nb[3],
                   sizeof(float) + y->nb[1]);
    c = sn_cont(ctx, c);
    c = add_channel_bias(ctx, c, l.b);
    c = sn_relu(ctx, c);

    struct sn_tensor * s = sn_reshape_4d(ctx, l.s, 1, 1, oc, 1);
    struct sn_tensor * t = sn_reshape_4d(ctx, l.t, 1, 1, oc, 1);
    return sn_add(ctx, sn_mul(ctx, c, s), t);
}

struct sn_tensor * build_stem(sn_context * ctx, Stem * m, struct sn_tensor * input) {
    struct sn_tensor * skips[6];
    struct sn_tensor * x = input;
    for (int i = 0; i < 6; i++) {
        x        = enc_conv(ctx, x, m->enc[i], &skips[i]);
    }

    x = dec_deconv(ctx, x, m->dec[0], kDecOut[0]);
    for (int j = 1; j < 6; j++) {
        x = sn_concat(ctx, skips[kSkipOf[j]], x, 2);
        x = dec_deconv(ctx, x, m->dec[j], kDecOut[j]);
    }

    // 4x4 dilation 2 pad 3：输出尺寸不变，1 → 2 通道
    struct sn_tensor * o = sn_conv_2d_direct(ctx, m->out_w, x, 1, 1, 3, 3, 2, 2);
    o                    = add_channel_bias(ctx, o, m->out_b);
    o                    = sn_sigmoid(ctx, o);
    return sn_mul(ctx, o, input);  // 掩码乘回输入幅度谱
}

}  // namespace

struct SpleeterNet::Impl {
    MappedFile           map;
    gguf_context *       gguf = nullptr;
    sn_context *         meta = nullptr;
    sn_backend_t         backend = nullptr;
    sn_context *         weight_ctx = nullptr;
    sn_backend_buffer_t  wbuf = nullptr;

    Stem     stems[2];
    sn_context *   graph_ctx = nullptr;
    uint8_t *      graph_buf = nullptr;
    sn_cgraph *    graph = nullptr;
    sn_gallocr_t   galloc = nullptr;
    sn_tensor *    input = nullptr;

    bool ready = false;
};

SpleeterNet::SpleeterNet() : impl_(std::make_unique<Impl>()) {}

SpleeterNet::~SpleeterNet() {
    Impl & m = *impl_;
    if (m.galloc) {
        sn_gallocr_free(m.galloc);
    }
    if (m.graph_ctx) {
        sn_free(m.graph_ctx);
        std::free(m.graph_buf);
    }
    if (m.wbuf) {
        sn_backend_buffer_free(m.wbuf);
    }
    if (m.weight_ctx) {
        sn_free(m.weight_ctx);
    }
    if (m.backend) {
        sn_backend_free(m.backend);
    }
    if (m.gguf) {
        gguf_free(m.gguf);
    }
    if (m.meta) {
        sn_free(m.meta);
    }
    m.map.close();
}

bool SpleeterNet::load(const std::string & gguf_path, int threads, std::string * err) {
    Impl & m = *impl_;

    if (!m.map.open(gguf_path.c_str())) {
        *err = "无法打开权重文件: " + gguf_path;
        return false;
    }
    struct gguf_init_params gp = { /*no_alloc=*/true, /*ctx=*/&m.meta };
    m.gguf                     = gguf_init_from_file(gguf_path.c_str(), gp);
    if (!m.gguf || !m.meta) {
        *err = "解析 GGUF 失败: " + gguf_path;
        return false;
    }
    // Lunar-QuadCore PR11 单文件：解析 priori.module.tool.spleeter.partition 指向的模块分区，
    // 模块内元数据键与张量名都带 `<module>.` 前缀，偏移仍相对根文件数据区。
    std::string key_prefix;
    const int64_t arch_key = gguf_find_key(m.gguf, "general.architecture");
    if (arch_key >= 0 && gguf_get_kv_type(m.gguf, arch_key) == GGUF_TYPE_STRING) {
        const char* arch_raw = gguf_get_val_str(m.gguf, arch_key);
        const std::string arch = arch_raw != nullptr ? arch_raw : "";
        if (arch == "priori_routing") {
            const int64_t fv = gguf_find_key(m.gguf, "priori.format_version");
            if (fv < 0 || gguf_get_val_u32(m.gguf, fv) != 3) {
                *err = "不支持的 Lunar-QuadCore 格式版本（仅支持 PR11 / format_version=3）: " + gguf_path;
                return false;
            }
            const int64_t av = gguf_find_key(m.gguf, "priori.architecture_variant");
            const char* variant_raw = av >= 0 && gguf_get_kv_type(m.gguf, av) == GGUF_TYPE_STRING
                                          ? gguf_get_val_str(m.gguf, av)
                                          : nullptr;
            const std::string variant = variant_raw != nullptr ? variant_raw : "";
            if (variant != "PR11") {
                *err = "仅支持 Lunar-QuadCore PR11 单文件（拒绝旧版架构变体: " + variant + "）: " + gguf_path;
                return false;
            }
            const int64_t rk = gguf_find_key(m.gguf, "priori.module.tool.spleeter.partition");
            if (rk < 0 || gguf_get_kv_type(m.gguf, rk) != GGUF_TYPE_STRING) {
                *err = "Lunar-QuadCore PR11 单文件缺少 tool.spleeter 模块分区: " + gguf_path;
                return false;
            }
            const char* part_raw = gguf_get_val_str(m.gguf, rk);
            const std::string part = part_raw != nullptr ? part_raw : "";
            if (part.empty()) {
                *err = "tool.spleeter 模块分区名为空: " + gguf_path;
                return false;
            }
            key_prefix = part + ".";
        }
    }
    const std::string version_key = key_prefix + "spleeter.version";
    const int64_t ver_key = gguf_find_key(m.gguf, version_key.c_str());
    if (ver_key < 0 || gguf_get_val_u32(m.gguf, ver_key) != 1) {
        *err = "不是 Spleeter v1 权重: " + gguf_path;
        return false;
    }
    // 图按固定的 chunk 形状建一次，权重声明的时间轴 / 频率轴必须与之一致。
    const std::string bins_key_name = key_prefix + "spleeter.bins";
    const std::string frames_key_name = key_prefix + "spleeter.chunk_frames";
    const int64_t bins_key   = gguf_find_key(m.gguf, bins_key_name.c_str());
    const int64_t frames_key = gguf_find_key(m.gguf, frames_key_name.c_str());
    if (bins_key < 0 || frames_key < 0 ||
        gguf_get_val_u32(m.gguf, bins_key) != (uint32_t) kSpleeterBins ||
        gguf_get_val_u32(m.gguf, frames_key) != (uint32_t) kSpleeterFrames) {
        *err = "权重的频率轴 / 时间轴与运行时不一致: " + gguf_path;
        return false;
    }
    const size_t data_offset = gguf_get_data_offset(m.gguf);

    // 权重张量：两个 stem 各 6 层编码 + 6 层解码 + 输出层
    size_t ctx_size = sn_tensor_overhead() * 256;
    struct sn_init_params ip = { ctx_size, nullptr, true };
    m.weight_ctx             = sn_init(ip);
    if (!m.weight_ctx) {
        *err = "分配权重上下文失败";
        return false;
    }

    static const char * kStemPrefix[2] = { "vocals", "accompaniment" };
    for (int s = 0; s < 2; s++) {
        Stem & st = m.stems[s];
        for (int i = 0; i < 6; i++) {
            st.enc[i].w = sn_new_tensor_4d(m.weight_ctx, SN_TYPE_F16, 5, 5, kEncCh[i], kEncCh[i + 1]);
            st.enc[i].b = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kEncCh[i + 1]);
            if (i < 5) {
                st.enc[i].s = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kEncCh[i + 1]);
                st.enc[i].t = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kEncCh[i + 1]);
            }
        }
        for (int j = 0; j < 6; j++) {
            st.dec[j].w = sn_new_tensor_4d(m.weight_ctx, SN_TYPE_F16, 5, 5, kDecOut[j], kDecIn[j]);
            st.dec[j].b = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kDecOut[j]);
            st.dec[j].s = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kDecOut[j]);
            st.dec[j].t = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, kDecOut[j]);
        }
        st.out_w = sn_new_tensor_4d(m.weight_ctx, SN_TYPE_F16, 4, 4, 1, 2);
        st.out_b = sn_new_tensor_1d(m.weight_ctx, SN_TYPE_F32, 2);
    }

    m.backend = cpu_backend_new(threads > 0 ? threads : selenode::default_cpu_threads());
    if (!m.backend) {
        *err = "初始化 CPU 后端失败";
        return false;
    }
    m.wbuf = sn_backend_alloc_ctx_tensors(m.weight_ctx, m.backend);
    if (!m.wbuf) {
        *err = "分配权重缓冲失败";
        return false;
    }

    auto load_tensor = [&](struct sn_tensor * dst, const std::string & name) -> bool {
        const std::string full_name = key_prefix + name;
        const int64_t idx = gguf_find_tensor(m.gguf, full_name.c_str());
        if (idx < 0) {
            *err = "缺少张量: " + full_name;
            return false;
        }
        struct sn_tensor * src = sn_get_tensor(m.meta, full_name.c_str());
        if (!src || sn_n_dims(src) != sn_n_dims(dst)) {
            *err = "张量维度不一致: " + full_name;
            return false;
        }
        for (int d = 0; d < sn_n_dims(dst); d++) {
            if (src->ne[d] != dst->ne[d]) {
                *err = "张量形状不一致: " + full_name;
                return false;
            }
        }
        const size_t nbytes = sn_nbytes(dst);
        const size_t off    = gguf_get_tensor_offset(m.gguf, idx);
        if (data_offset + off + nbytes > m.map.size) {
            *err = "权重被截断: " + full_name;
            return false;
        }
        sn_backend_tensor_set(dst, m.map.data + data_offset + off, 0, nbytes);
        return true;
    };

    for (int s = 0; s < 2; s++) {
        Stem &              st = m.stems[s];
        const std::string   p  = kStemPrefix[s];
        for (int i = 0; i < 6; i++) {
            const std::string base = p + ".enc." + std::to_string(i);
            if (!load_tensor(st.enc[i].w, base + ".w") || !load_tensor(st.enc[i].b, base + ".b")) {
                return false;
            }
            if (i < 5 && (!load_tensor(st.enc[i].s, base + ".s") || !load_tensor(st.enc[i].t, base + ".t"))) {
                return false;
            }
        }
        for (int j = 0; j < 6; j++) {
            const std::string base = p + ".dec." + std::to_string(j);
            if (!load_tensor(st.dec[j].w, base + ".w") || !load_tensor(st.dec[j].b, base + ".b") ||
                !load_tensor(st.dec[j].s, base + ".s") || !load_tensor(st.dec[j].t, base + ".t")) {
                return false;
            }
        }
        if (!load_tensor(st.out_w, p + ".out.w") || !load_tensor(st.out_b, p + ".out.b")) {
            return false;
        }
    }

    gguf_free(m.gguf);
    m.gguf = nullptr;
    sn_free(m.meta);
    m.meta = nullptr;
    m.map.close();

    // 静态图：chunk 形状固定，只建一次
    const size_t graph_mem = sn_tensor_overhead() * 2048 + sn_graph_overhead_custom(8192, false);
    m.graph_buf            = (uint8_t *) std::malloc(graph_mem);
    if (!m.graph_buf) {
        *err = "分配图上下文失败";
        return false;
    }
    struct sn_init_params gp2 = { graph_mem, m.graph_buf, true };
    m.graph_ctx               = sn_init(gp2);
    if (!m.graph_ctx) {
        *err = "初始化图上下文失败";
        return false;
    }

    m.input = sn_new_tensor_4d(m.graph_ctx, SN_TYPE_F32, kSpleeterBins, kSpleeterFrames, kSpleeterChunks, 1);
    sn_set_name(m.input, "spleeter_input");
    sn_set_input(m.input);
    for (int s = 0; s < 2; s++) {
        m.stems[s].graph_out = build_stem(m.graph_ctx, &m.stems[s], m.input);
        sn_set_name(m.stems[s].graph_out, s == 0 ? "spleeter_vocals" : "spleeter_accompaniment");
        sn_set_output(m.stems[s].graph_out);
    }

    m.graph = sn_new_graph_custom(m.graph_ctx, 8192, false);
    sn_build_forward_expand(m.graph, m.stems[0].graph_out);
    sn_build_forward_expand(m.graph, m.stems[1].graph_out);

    m.galloc = sn_gallocr_new(sn_backend_get_default_buffer_type(m.backend));
    if (!m.galloc || !sn_gallocr_alloc_graph(m.galloc, m.graph)) {
        *err = "图内存分配失败";
        return false;
    }

    fprintf(stderr, "[Separate] Spleeter 2stems 已装载：%d 节点，权重 %.1f MB，线程 %d\n",
            sn_graph_n_nodes(m.graph), (double) sn_backend_buffer_get_size(m.wbuf) / (1024.0 * 1024.0),
            threads > 0 ? threads : selenode::default_cpu_threads());
    m.ready = true;
    return true;
}

bool SpleeterNet::run(const float * mag, float * vocals, float * accompaniment, std::string * err) {
    Impl & m = *impl_;
    if (!m.ready) {
        *err = "人声分离模型未装载";
        return false;
    }
    const size_t n = (size_t) kSpleeterBins * kSpleeterFrames * kSpleeterChunks;
    sn_backend_tensor_set(m.input, mag, 0, n * sizeof(float));
    if (sn_backend_graph_compute(m.backend, m.graph) != SN_STATUS_SUCCESS) {
        *err = "人声分离推理失败";
        return false;
    }
    sn_backend_tensor_get(m.stems[0].graph_out, vocals, 0, n * sizeof(float));
    sn_backend_tensor_get(m.stems[1].graph_out, accompaniment, 0, n * sizeof(float));
    return true;
}

}  // namespace selenode_audio
