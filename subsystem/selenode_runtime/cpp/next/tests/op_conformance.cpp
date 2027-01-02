// 算子一致性测试：sn CPU 结果 vs 标量参考实现。
//
// 目的不是测 sn 正确性，而是锁定新运行时 foundation/operator 的调用口径
// （形状约定、列主序索引、rope 旋转顺序），后续模型层只依赖这些算子。
#include "foundation/context.h"
#include "foundation/graph.h"
#include "foundation/tensor.h"
#include "operator/ops.h"
#include "kvstore/kv_store.h"

#include <cmath>
#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

using namespace selenode;

namespace {

int g_failures = 0;
int g_checks = 0;

void check(bool cond, const char* what, const char* file, int line) {
    ++g_checks;
    if (!cond) {
        ++g_failures;
        std::printf("  FAIL %s (%s:%d)\n", what, file, line);
    }
}

#define CHECK(cond) check((cond), #cond, __FILE__, __LINE__)

void check_close(const char* what, float got, float want, float tol, int index) {
    ++g_checks;
    if (!(std::fabs(got - want) <= tol)) {
        ++g_failures;
        std::printf("  FAIL %s[%d]: got %.8f want %.8f (tol %.1e)\n", what, index, got, want, tol);
    }
}

void fill(Tensor t, const std::vector<float>& values) {
    CHECK(t.valid());
    CHECK(t.bytes() == values.size() * sizeof(float));
    std::memcpy(t.data(), values.data(), values.size() * sizeof(float));
}

std::vector<float> read_f32(Tensor t) {
    std::vector<float> out(static_cast<size_t>(t.elements()));
    std::memcpy(out.data(), t.data(), out.size() * sizeof(float));
    return out;
}

// ---------------------------------------------------------------- add / mul
void test_add_mul() {
    std::printf("[test] add/mul\n");
    Context ctx(32u << 20);
    auto a = ctx.create_2d(DType::F32, 4, 3, "a");
    auto b = ctx.create_2d(DType::F32, 4, 3, "b");
    std::vector<float> av(12), bv(12);
    for (int i = 0; i < 12; ++i) {
        av[static_cast<size_t>(i)] = 0.5f * static_cast<float>(i) - 2.0f;
        bv[static_cast<size_t>(i)] = 1.25f - 0.1f * static_cast<float>(i);
    }
    fill(a, av);
    fill(b, bv);

    auto sum = op::add(ctx, a, b, "sum");
    auto prod = op::mul(ctx, a, b, "prod");

    Graph g(ctx);
    CHECK(g.compute({sum, prod}, 4));
    CHECK(g.node_count() >= 2);

    auto got_sum = read_f32(sum);
    auto got_prod = read_f32(prod);
    for (int i = 0; i < 12; ++i) {
        check_close("add", got_sum[static_cast<size_t>(i)],
                    av[static_cast<size_t>(i)] + bv[static_cast<size_t>(i)], 1e-6f, i);
        check_close("mul", got_prod[static_cast<size_t>(i)],
                    av[static_cast<size_t>(i)] * bv[static_cast<size_t>(i)], 1e-6f, i);
    }
}

// ---------------------------------------------------------------- matmul
void test_matmul() {
    std::printf("[test] matmul\n");
    Context ctx(64u << 20);
    const int64_t k = 5, n = 3, m = 4;
    auto a = ctx.create_2d(DType::F32, k, n, "a");  // [k, n]
    auto b = ctx.create_2d(DType::F32, k, m, "b");  // [k, m]
    std::vector<float> av(static_cast<size_t>(k * n)), bv(static_cast<size_t>(k * m));
    for (int64_t i = 0; i < k * n; ++i) av[static_cast<size_t>(i)] = 0.1f * static_cast<float>(i) - 0.7f;
    for (int64_t i = 0; i < k * m; ++i) bv[static_cast<size_t>(i)] = 0.05f * static_cast<float>(i) + 0.3f;
    fill(a, av);
    fill(b, bv);

    auto out = op::matmul(ctx, a, b, "ab");
    Graph g(ctx);
    CHECK(g.compute(out, 4));
    CHECK(out.ne(0) == n);
    CHECK(out.ne(1) == m);

    auto got = read_f32(out);
    for (int64_t col = 0; col < n; ++col) {
        for (int64_t row = 0; row < m; ++row) {
            float want = 0.0f;
            for (int64_t i = 0; i < k; ++i) {
                want += av[static_cast<size_t>(i + k * col)] * bv[static_cast<size_t>(i + k * row)];
            }
            check_close("matmul", got[static_cast<size_t>(col + n * row)], want, 1e-5f,
                        static_cast<int>(col + n * row));
        }
    }
}

// ---------------------------------------------------------------- rms_norm
void test_rms_norm() {
    std::printf("[test] rms_norm\n");
    Context ctx(16u << 20);
    const int64_t d = 8, rows = 2;
    auto x = ctx.create_2d(DType::F32, d, rows, "x");
    std::vector<float> xv(static_cast<size_t>(d * rows));
    for (int64_t i = 0; i < d * rows; ++i) {
        xv[static_cast<size_t>(i)] = 0.3f * static_cast<float>(i) - 1.0f;
    }
    fill(x, xv);

    const float eps = 1e-6f;
    auto y = op::rms_norm(ctx, x, eps, "y");
    Graph g(ctx);
    CHECK(g.compute(y, 4));

    auto got = read_f32(y);
    for (int64_t r = 0; r < rows; ++r) {
        double ss = 0.0;
        for (int64_t i = 0; i < d; ++i) {
            const double v = xv[static_cast<size_t>(i + d * r)];
            ss += v * v;
        }
        const float inv = static_cast<float>(1.0 / std::sqrt(ss / static_cast<double>(d) + eps));
        for (int64_t i = 0; i < d; ++i) {
            check_close("rms_norm", got[static_cast<size_t>(i + d * r)],
                        xv[static_cast<size_t>(i + d * r)] * inv, 1e-6f,
                        static_cast<int>(i + d * r));
        }
    }
}

// ---------------------------------------------------------------- softmax
void test_softmax() {
    std::printf("[test] softmax\n");
    Context ctx(16u << 20);
    const int64_t d = 7, rows = 3;
    auto x = ctx.create_2d(DType::F32, d, rows, "x");
    std::vector<float> xv(static_cast<size_t>(d * rows));
    for (int64_t i = 0; i < d * rows; ++i) {
        xv[static_cast<size_t>(i)] = 0.4f * static_cast<float>(i) - 3.0f;
    }
    fill(x, xv);

    auto y = op::softmax(ctx, x, "y");
    Graph g(ctx);
    CHECK(g.compute(y, 4));

    auto got = read_f32(y);
    for (int64_t r = 0; r < rows; ++r) {
        float max_v = -INFINITY;
        for (int64_t i = 0; i < d; ++i) max_v = std::max(max_v, xv[static_cast<size_t>(i + d * r)]);
        double sum = 0.0;
        for (int64_t i = 0; i < d; ++i) {
            sum += std::exp(static_cast<double>(xv[static_cast<size_t>(i + d * r)] - max_v));
        }
        for (int64_t i = 0; i < d; ++i) {
            const float want = static_cast<float>(
                std::exp(static_cast<double>(xv[static_cast<size_t>(i + d * r)] - max_v)) / sum);
            check_close("softmax", got[static_cast<size_t>(i + d * r)], want, 1e-6f,
                        static_cast<int>(i + d * r));
        }
    }
}

// ---------------------------------------------------------------- silu / gelu
void test_activation() {
    std::printf("[test] silu/gelu\n");
    Context ctx(16u << 20);
    const int64_t n = 16;
    auto x = ctx.create_1d(DType::F32, n, "x");
    std::vector<float> xv(static_cast<size_t>(n));
    for (int64_t i = 0; i < n; ++i) {
        xv[static_cast<size_t>(i)] = -3.0f + 0.375f * static_cast<float>(i);
    }
    fill(x, xv);

    auto ys = op::silu(ctx, x, "silu");
    auto yg = op::gelu(ctx, x, "gelu");
    Graph g(ctx);
    CHECK(g.compute({ys, yg}, 4));

    auto got_s = read_f32(ys);
    auto got_g = read_f32(yg);
    for (int64_t i = 0; i < n; ++i) {
        const float v = xv[static_cast<size_t>(i)];
        const float want_s = v / (1.0f + std::exp(-v));
        // sn 的 gelu 走 f16 查表（tanh 近似），容差放宽到 2e-3。
        const float c = 0.7978845608028654f * (v + 0.044715f * v * v * v);
        const float want_g = 0.5f * v * (1.0f + std::tanh(c));
        check_close("silu", got_s[static_cast<size_t>(i)], want_s, 1e-6f, static_cast<int>(i));
        check_close("gelu", got_g[static_cast<size_t>(i)], want_g, 2e-3f, static_cast<int>(i));
    }
}

// ---------------------------------------------------------------- abs / sgn / sqrt / repeat
// qwen4exp 的 Engram 门控用 |s| 开方再乘符号，超连接用 repeat 把一条流铺成 hc 条。
void test_unary_ext() {
    std::printf("[test] abs/sgn/sqrt/repeat\n");
    Context ctx(32u << 20);
    const int64_t n = 8;
    auto x = ctx.create_1d(DType::F32, n, "x");
    std::vector<float> xv(static_cast<size_t>(n));
    for (int64_t i = 0; i < n; ++i) {
        xv[static_cast<size_t>(i)] = 0.25f * static_cast<float>(i) - 1.0f;
    }
    fill(x, xv);

    auto ya = op::abs(ctx, x, "abs");
    auto ys = op::sgn(ctx, x, "sgn");
    auto yq = op::sqrt(ctx, op::abs(ctx, x, "abs2"), "sqrt");

    // 一条 [4, 1, 3] 流铺成 [4, 2, 3]：第二个流的每一行都是第一份的副本。
    auto src = ctx.create_3d(DType::F32, 4, 1, 3, "src");
    std::vector<float> sv(12);
    for (size_t i = 0; i < sv.size(); ++i) {
        sv[i] = 0.5f + 0.25f * static_cast<float>(i);
    }
    fill(src, sv);
    auto rep = op::repeat_to(ctx, src, 4, 2, 3, "rep");

    Graph g(ctx);
    CHECK(g.compute({ya, ys, yq, rep}, 4));

    auto got_a = read_f32(ya);
    auto got_s = read_f32(ys);
    auto got_q = read_f32(yq);
    for (int64_t i = 0; i < n; ++i) {
        const float v = xv[static_cast<size_t>(i)];
        check_close("abs", got_a[static_cast<size_t>(i)], std::fabs(v), 1e-6f, static_cast<int>(i));
        check_close("sqrt", got_q[static_cast<size_t>(i)], std::sqrt(std::fabs(v)), 1e-6f,
                    static_cast<int>(i));
        const float want_s = v > 0.0f ? 1.0f : (v < 0.0f ? -1.0f : 0.0f);
        check_close("sgn", got_s[static_cast<size_t>(i)], want_s, 0.0f, static_cast<int>(i));
    }

    auto got_r = read_f32(rep);
    CHECK(got_r.size() == 24);
    for (int64_t t = 0; t < 3; ++t) {
        for (int64_t s = 0; s < 2; ++s) {
            for (int64_t d = 0; d < 4; ++d) {
                const size_t index = static_cast<size_t>(d + 4 * (s + 2 * t));
                check_close("repeat", got_r[index], sv[static_cast<size_t>(d + 4 * t)], 0.0f,
                            static_cast<int>(index));
            }
        }
    }
}

// ---------------------------------------------------------------- rope (NEOX)
void test_rope() {
    std::printf("[test] rope\n");
    Context ctx(32u << 20);
    const int64_t head_dim = 8, heads = 2, seq = 3;
    auto x = ctx.create_3d(DType::F32, head_dim, heads, seq, "x");
    auto pos = ctx.create_1d(DType::I32, seq, "pos");
    std::vector<float> xv(static_cast<size_t>(head_dim * heads * seq));
    for (size_t i = 0; i < xv.size(); ++i) {
        xv[i] = std::sin(0.37f * static_cast<float>(i));
    }
    fill(x, xv);
    std::vector<int32_t> pv = {0, 1, 2};
    std::memcpy(pos.data(), pv.data(), pv.size() * sizeof(int32_t));

    op::RopeConfig cfg;
    cfg.n_dims = static_cast<int>(head_dim);
    cfg.type = op::RopeType::NeoX;
    cfg.n_ctx_orig = 4096;
    cfg.freq_base = 10000.0f;
    auto y = op::rope(ctx, x, pos, cfg, "y");

    Graph g(ctx);
    CHECK(g.compute(y, 4));

    auto got = read_f32(y);
    const int half = static_cast<int>(head_dim / 2);
    for (int64_t s = 0; s < seq; ++s) {
        for (int64_t h = 0; h < heads; ++h) {
            const int64_t base = head_dim * (h + heads * s);
            for (int i = 0; i < half; ++i) {
                const double theta =
                    static_cast<double>(pv[static_cast<size_t>(s)]) * std::pow(10000.0, -2.0 * i / head_dim);
                const float c = static_cast<float>(std::cos(theta));
                const float sn = static_cast<float>(std::sin(theta));
                const float x0 = xv[static_cast<size_t>(base + i)];
                const float x1 = xv[static_cast<size_t>(base + i + half)];
                check_close("rope_cos", got[static_cast<size_t>(base + i)], x0 * c - x1 * sn, 1e-5f,
                            static_cast<int>(base + i));
                check_close("rope_sin", got[static_cast<size_t>(base + i + half)], x0 * sn + x1 * c,
                            1e-5f, static_cast<int>(base + i + half));
            }
        }
    }
}

// ---------------------------------------------------------------- get_rows
void test_get_rows() {
    std::printf("[test] get_rows\n");
    Context ctx(16u << 20);
    const int64_t d = 4, rows = 5, picks = 3;
    auto table = ctx.create_2d(DType::F32, d, rows, "table");
    auto ids = ctx.create_1d(DType::I32, picks, "ids");
    std::vector<float> tv(static_cast<size_t>(d * rows));
    for (size_t i = 0; i < tv.size(); ++i) tv[i] = 0.25f * static_cast<float>(i);
    fill(table, tv);
    std::vector<int32_t> iv = {4, 0, 2};
    std::memcpy(ids.data(), iv.data(), iv.size() * sizeof(int32_t));

    auto out = op::get_rows(ctx, table, ids, "rows");
    Graph g(ctx);
    CHECK(g.compute(out, 4));
    CHECK(out.ne(0) == d);
    CHECK(out.ne(1) == picks);

    auto got = read_f32(out);
    for (int64_t p = 0; p < picks; ++p) {
        for (int64_t i = 0; i < d; ++i) {
            check_close("get_rows", got[static_cast<size_t>(i + d * p)],
                        tv[static_cast<size_t>(i + d * iv[static_cast<size_t>(p)])], 0.0f,
                        static_cast<int>(i + d * p));
        }
    }
}

// ---------------------------------------------------------------- view / reshape / permute / cont
void test_layout() {
    std::printf("[test] layout\n");
    Context ctx(32u << 20);
    auto base = ctx.create_1d(DType::F32, 10, "base");
    std::vector<float> bv(10);
    for (int i = 0; i < 10; ++i) bv[static_cast<size_t>(i)] = static_cast<float>(i);
    fill(base, bv);

    auto view = op::view_1d(ctx, base, 4, 2 * sizeof(float), "view");
    CHECK(view.is_view());
    CHECK(view.ne(0) == 4);
    CHECK(static_cast<const char*>(view.data()) ==
          static_cast<const char*>(base.data()) + 2 * sizeof(float));
    auto viewed = read_f32(view);
    for (int i = 0; i < 4; ++i) {
        check_close("view", viewed[static_cast<size_t>(i)], bv[static_cast<size_t>(i + 2)], 0.0f, i);
    }

    auto m = ctx.create_2d(DType::F32, 4, 6, "m");
    std::vector<float> mv(24);
    for (int i = 0; i < 24; ++i) mv[static_cast<size_t>(i)] = 0.5f * static_cast<float>(i) - 3.0f;
    fill(m, mv);

    auto r3 = op::reshape_3d(ctx, m, 4, 2, 3, "r3");
    CHECK(r3.ne(0) == 4 && r3.ne(1) == 2 && r3.ne(2) == 3);
    CHECK(r3.is_contiguous());

    auto p = op::permute(ctx, m, 1, 0, 2, 3, "perm");
    CHECK(p.ne(0) == 6 && p.ne(1) == 4);
    CHECK(!p.is_contiguous());

    auto c = op::cont(ctx, p, "cont");
    Graph g(ctx);
    CHECK(g.compute(c, 4));
    CHECK(c.is_contiguous());
    CHECK(c.ne(0) == 6 && c.ne(1) == 4);
    auto got = read_f32(c);
    for (int col = 0; col < 4; ++col) {
        for (int row = 0; row < 6; ++row) {
            // c 形状 [6,4]：c[row + 6*col] = m[col + 4*row]
            check_close("cont", got[static_cast<size_t>(row + 6 * col)],
                        mv[static_cast<size_t>(col + 4 * row)], 0.0f, row + 6 * col);
        }
    }
}

// 媒体内容指纹必须参与 KV 前缀比对：像素变了，前缀指纹必须跟着变。
void test_media_hash() {
    std::printf("[test] media fingerprint\n");
    channel::MediaEmbedding a;
    a.token_offset = 3;
    a.n_tokens = 4;
    a.grid_w = 2;
    a.grid_h = 2;
    a.values = {1.0f, 2.0f, 3.0f, 4.0f};
    a.content_hash = 0x1111222233334444ull;
    channel::MediaEmbedding b = a;

    CHECK(kvstore::media_hash(std::vector<channel::MediaEmbedding>{a}) ==
          kvstore::media_hash(std::vector<channel::MediaEmbedding>{b}));
    b.content_hash = 0x5555666677778888ull;
    CHECK(kvstore::media_hash(std::vector<channel::MediaEmbedding>{a}) !=
          kvstore::media_hash(std::vector<channel::MediaEmbedding>{b}));
    CHECK(kvstore::media_hash(std::vector<channel::MediaEmbedding>{}) == 0);
    CHECK(kvstore::media_hash_prefix(std::vector<channel::MediaEmbedding>{}, 100) == 0);

    // 前缀指纹：快照只覆盖旧前缀时，追加的新图片不参与比较，旧指纹仍相等。
    channel::MediaEmbedding c = a;
    c.token_offset = 10;
    c.content_hash = 0x9999aaaabbbbccccull;
    const std::vector<channel::MediaEmbedding> pair{a, c};
    CHECK(kvstore::media_hash_prefix(pair, 12) == kvstore::media_hash(pair));
    CHECK(kvstore::media_hash_prefix(pair, 10) ==
          kvstore::media_hash(std::vector<channel::MediaEmbedding>{a}));
    CHECK(kvstore::media_hash_prefix(pair, 3) == 0);
}

// ---------------------------------------------------------------- q4_0 matmul
// Q4_0 权重乘 F32 激活：按 llama.cpp 的块布局手工编码，再与反量化参考比对。
void test_q4_0_matmul() {
    std::printf("[test] q4_0 matmul\n");
    Context ctx(64u << 20);
    const int64_t k = 64;   // 两个 Q4_0 块
    const int64_t n = 3;    // 三行权重
    const int64_t blocks = k / 32;
    int64_t ne[2] = {k, n};
    auto a = ctx.create_raw(SN_TYPE_Q4_0, 2, ne, "w4");
    CHECK(a.valid());
    auto b = ctx.create_2d(DType::F32, k, 1, "x");
    std::vector<float> xv(static_cast<size_t>(k));
    for (int64_t i = 0; i < k; ++i) {
        xv[static_cast<size_t>(i)] = 0.07f * static_cast<float>(i) - 1.3f;
    }
    fill(b, xv);

    // 每块 18 字节：fp16 缩放 + 16 字节（低半字节 0..15，高半字节 16..31，存值 = 真值 + 8）。
    auto* raw = static_cast<uint8_t*>(a.data());
    const size_t block_bytes = 18;
    std::vector<std::vector<float>> ref(static_cast<size_t>(n), std::vector<float>(k, 0.0f));
    for (int64_t r = 0; r < n; ++r) {
        for (int64_t bi = 0; bi < blocks; ++bi) {
            uint8_t* blk = raw + (static_cast<size_t>(r) * blocks + bi) * block_bytes;
            std::vector<int8_t> q(32);
            for (int j = 0; j < 32; ++j) {
                q[static_cast<size_t>(j)] = static_cast<int8_t>(((j * 7 + r * 3 + bi) % 16) - 8);
            }
            std::memset(blk + 2, 0, 16);
            for (int j = 0; j < 16; ++j) {
                blk[2 + j] = static_cast<uint8_t>((q[static_cast<size_t>(j)] + 8) & 0x0F) |
                             static_cast<uint8_t>(((q[static_cast<size_t>(j + 16)] + 8) & 0x0F) << 4);
            }
            // fp16 缩放：0.25 的位模式固定为 0x3400。
            blk[0] = 0x00;
            blk[1] = 0x34;
            for (int j = 0; j < 32; ++j) {
                ref[static_cast<size_t>(r)][static_cast<size_t>(bi) * 32 + j] =
                    0.25f * static_cast<float>(q[static_cast<size_t>(j)]);
            }
        }
    }

    auto out = op::matmul(ctx, a, b, "w4x");
    Graph g(ctx);
    CHECK(g.compute(out, 4));
    CHECK(out.ne(0) == n);
    auto got = read_f32(out);
    for (int64_t r = 0; r < n; ++r) {
        float want = 0.0f;
        for (int64_t i = 0; i < k; ++i) {
            want += ref[static_cast<size_t>(r)][static_cast<size_t>(i)] * xv[static_cast<size_t>(i)];
        }
        // q4 权重配 q8 激活量化，误差在 1e-2～1e-1 量级属正常量化噪声，按相对 5% 判定。
        const float tol = std::max(5e-2f, 0.05f * std::fabs(want));
        check_close("q4_0_matmul", got[static_cast<size_t>(r)], want, tol, static_cast<int>(r));
    }
}

} // namespace

int main() {
    test_add_mul();
    test_matmul();
    test_q4_0_matmul();
    test_rms_norm();
    test_softmax();
    test_activation();
    test_unary_ext();
    test_rope();
    test_get_rows();
    test_layout();
    test_media_hash();

    std::printf("\n断言 %d 项，失败 %d 项\n", g_checks, g_failures);
    if (g_failures == 0) {
        std::printf("op_conformance: PASS\n");
        return 0;
    }
    std::printf("op_conformance: FAIL\n");
    return 1;
}

