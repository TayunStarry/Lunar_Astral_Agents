// src/core/shard_manifest.cpp - the pack manifest, synthesized from a standard published GGUF.
//
// WHAT THIS IS FOR.  The engine's arena (the dense weights in VRAM) used to be filled from `pack/index.txt` +
// `pack/dense.bin`, written offline by tools/pack_index.py from a REPACKED file: fused tensors split on disk
// (`attn_qkv_gate` -> `attn_qkv` + `attn_gate`), the f32 routers pre-converted to bf16, the Q8_0 hyper-connection
// projections pre-dequantized.  That repack is 809 MiB of copied weights and a second model file to keep.
//
// This writes the SAME manifest against the file Unsloth publishes.  Every row's `file` column is 16 + the shard
// index, so the loader reads the bytes where they already are; the de-fusing becomes a row slice and the two
// conversions happen in the loader (weights.cpp), which keeps the arena BYTE-IDENTICAL to the packed one.  That
// equality is the whole design: identical arena bytes mean identical kernels, identical VRAM and identical
// tok/s, so accepting a standard file cannot cost speed.
#include "kernel/core/shard_manifest.hpp"

#include "kernel/artifact/gguf_reader.hpp"
#include "kernel/core/family_layout.hpp"

#include <cstdio>
#include <cstring>
#include <cstdlib>
#include <filesystem>
#include <map>
#include <memory>
#include <set>
#include <string>
#include <system_error>
#include <vector>

namespace strata::core {
namespace {

constexpr int kAlign = 64;

struct Row {
    std::string name;
    int file = 0;                 ///< 16 + shard index
    int kind = 0;                 ///< WeightKind; 6 = Q8_0 source -> bf16 arena
    uint64_t src_off = 0, src_bytes = 0, dst_off = 0, dst_bytes = 0;
    int64_t ne0 = 0, ne1 = 0;
    int code_bits = 0, code_bias = 0, group_elems = 0, codebook = 0, has_offset = 0;
    uint64_t codes_bytes = 0, scales_bytes = 0, offset_bytes = 0;
    int scales_fp16 = 0, act_kind = 0;
};

struct Fmt {
    int bits, bias, group, codebook, has_offset, act;
};

/// The quantized forms a published file carries.  `group` is the code-block width in the arena's characterisation;
/// these rows are shape-only (the GGUF serves them), so the numbers are metadata, not a layout.
bool quant_fmt(uint32_t type, Fmt& f) {
    switch (type) {
        case 2: f = {4, 8, 32, 0, 1, 0}; return true;    // Q4_0
        case 3: f = {4, 8, 32, 0, 1, 0}; return true;    // Q4_1
        case 6: f = {5, 0, 32, 0, 1, 0}; return true;    // Q5_0
        case 7: f = {5, 0, 32, 0, 1, 0}; return true;    // Q5_1
        case 8: f = {8, 0, 32, 0, 0, 0}; return true;    // Q8_0
        case 10: f = {2, 0, 32, 0, 0, 1}; return true;   // Q2_K
        case 11: f = {3, 0, 32, 0, 0, 1}; return true;   // Q3_K
        case 12: f = {4, 0, 32, 0, 0, 1}; return true;   // Q4_K
        case 13: f = {5, 0, 32, 0, 0, 1}; return true;   // Q5_K
        case 14: f = {6, 0, 32, 0, 0, 1}; return true;   // Q6_K
        case 20: f = {4, 0, 32, 1, 0, 0}; return true;   // IQ4_NL
        case 23: f = {4, 0, 32, 1, 1, 1}; return true;   // IQ4_XS
        default: return false;
    }
}

/// The FORM table of tools/iq_pack.py: which dense tensors the engine holds as bf16 (or f16) rather than as the
/// file's quantized bytes.  0 = as stored, 1 = bf16, 2 = f16.
int form_of(const std::string& suffix) {
    static const std::set<std::string> bf16 = {
        "ffn_gate_inp.weight", "ffn_gate_inp_shexp.weight", "output_hc_down.weight", "output_hc_up.weight",
        "indexer.k_proj.weight", "indexer.q_proj.weight", "ple_key.weight", "ple_value.weight",
        "hc_attn_down.weight", "hc_attn_up.weight", "hc_attn_inject.weight",
        "hc_ffn_down.weight", "hc_ffn_up.weight", "hc_ffn_inject.weight",
        "ssm_alpha.weight", "ssm_beta.weight"};
    if (bf16.count(suffix)) return 1;
    if (suffix == "ple_conv1d.weight") return 2;
    return 0;
}

/// `blk.<l>.suffix` / `global`, as (layer, suffix).  layer = -1 for a global tensor.
void split_name(const std::string& name, int64_t& layer, std::string& suffix) {
    layer = -1;
    if (name.rfind("blk.", 0) != 0) { suffix = name; return; }
    layer = std::strtoll(name.c_str() + 4, nullptr, 10);
    const size_t dot = name.find('.', 4);
    suffix = dot == std::string::npos ? std::string() : name.substr(dot + 1);
}

uint64_t tensor_bytes(const strata::TensorInfo& t) {
    int be = 0, bb = 0;
    if (!strata::block_geometry(t.type, be, bb)) return 0;
    uint64_t elems = 1;
    for (uint64_t d : t.shape) elems *= d;
    if (t.shape.empty() || t.shape[0] % (uint64_t) be != 0) return 0;
    return elems / (uint64_t) be * (uint64_t) bb;
}

struct Builder {
    std::vector<Row> rows;
    std::vector<std::string> experts;
    uint64_t cursor = 0;
    std::string err;

    void push(Row r) {
        r.dst_off = cursor;
        cursor += (r.dst_bytes + kAlign - 1) / kAlign * kAlign;
        rows.push_back(std::move(r));
    }

    /// One canonical tensor from `src` (whose payload starts at `src_off`), taking `rows_take` rows of `ne0`
    /// values beginning at row `row_begin`.  `t` is the FILE tensor; the arena bytes are derived from it.
    void emit(const std::string& name, int shard, const strata::TensorInfo& t, uint64_t src_off, int64_t ne0,
              int64_t ne1, int64_t row_begin, uint64_t file_bytes) {
        int64_t layer = -1;
        std::string suffix;
        split_name(name, layer, suffix);
        const int form = form_of(suffix);
        const int64_t elems = ne0 * (ne1 > 0 ? ne1 : 1);
        Row r;
        r.name = name;
        r.file = 16 + shard;
        r.ne0 = ne0;
        r.ne1 = ne1;
        // the source rows are contiguous in the file: this is the slice's own byte span
        const uint64_t total_rows = t.shape.size() > 1 ? t.shape[1] : 1;
        const uint64_t row_bytes = (uint64_t) file_bytes / total_rows;
        r.src_off = src_off + (uint64_t) row_begin * row_bytes;
        r.src_bytes = row_bytes * (uint64_t) (ne1 > 0 ? ne1 : 1);
        const bool quant = t.type != 0 && t.type != 1 && t.type != 30;
        if (!quant) {
            if (t.type == 30) {                       // bf16 in the file: a 16-bit copy either way
                r.kind = 4;
                r.src_bytes = (uint64_t) elems * 2;
                r.dst_bytes = (uint64_t) elems * 2;
            } else if (t.type == 1) {                 // f16
                r.kind = 5;
                r.src_bytes = (uint64_t) elems * 2;
                r.dst_bytes = (uint64_t) elems * 2;
            } else if (form == 1) {                   // f32 value -> bf16 (high 16 bits: exact)
                r.kind = 1;
                r.src_bytes = (uint64_t) elems * 4;
                r.dst_bytes = (uint64_t) elems * 2;
            } else if (form == 2) {                   // f32 value -> f16 (a real conversion)
                r.kind = 3;
                r.src_bytes = (uint64_t) elems * 4;
                r.dst_bytes = (uint64_t) elems * 2;
            } else {
                r.kind = 2;                           // f32 verbatim
                r.src_bytes = (uint64_t) elems * 4;
                r.dst_bytes = (uint64_t) elems * 4;
            }
            push(std::move(r));
            return;
        }
        if (form != 0) {
            // A quantized tensor the engine holds as bf16: the hyper-connection projections and the PLE value are
            // Q8_0 in a standard file.  The pack pre-dequantized them; the loader does it in place from here, with
            // the same round-to-nearest-even, so the arena matches.
            if (t.type != 8) {
                err = name + ": a " + strata::gguf_type_name(t.type) + " tensor the FORM table wants in bf16; this "
                      "manifest writer only dequantizes Q8_0 (repack with tools/iq_pack.py for this file)";
                return;
            }
            r.kind = 6;
            r.src_bytes = (uint64_t) elems / 32 * 34;
            r.dst_bytes = (uint64_t) elems * 2;
            push(std::move(r));
            return;
        }
        // Quantized and served from the GGUF by NativeDense / NativeHead: a shape, no bytes.
        Fmt f{};
        if (!quant_fmt(t.type, f)) {
            err = name + ": unknown quantized type " + std::to_string(t.type);
            return;
        }
        r.kind = 0;
        r.src_off = 0;
        r.src_bytes = 0;
        r.dst_bytes = 0;
        r.code_bits = f.bits;
        r.code_bias = f.bias;
        r.group_elems = f.group;
        r.codebook = f.codebook;
        r.has_offset = f.has_offset;
        r.act_kind = f.act;
        push(std::move(r));
    }
};

}  // namespace

bool manifest_from_shards(const std::vector<std::string>& shards, const std::string& dir, std::string& err) {
    if (shards.empty()) { err = "no GGUF shards"; return false; }
    std::error_code ec;
    std::filesystem::create_directories(dir, ec);
    if (ec) { err = "cannot create " + dir + ": " + ec.message(); return false; }
    std::vector<std::unique_ptr<strata::GgufFile>> files;
    try {
        for (const auto& p : shards) files.emplace_back(new strata::GgufFile(p));
    } catch (const std::exception& e) {
        err = std::string("cannot read a GGUF shard: ") + e.what();
        return false;
    }
    ModelGeometry g;
    int64_t top_k = 0;
    if (!geometry_from_gguf(*files[0], g, top_k, err)) return false;

    // name -> (shard, tensor).  A split model keeps every layer in one shard and global tables in another.
    struct Src { int shard; const strata::TensorInfo* t; };
    std::map<std::string, Src> by_name;
    for (size_t i = 0; i < files.size(); ++i)
        for (const auto& t : files[i]->tensors()) by_name.emplace(t.name, Src{(int) i, &t});

    Builder b;
    auto at = [&](const Src& s) {   // the absolute file offset of a tensor's payload
        return files[(size_t) s.shard]->data_start() + s.t->offset;
    };
    auto find = [&](const std::string& n, Src& out) {
        const auto it = by_name.find(n);
        if (it == by_name.end()) return false;
        out = it->second;
        return true;
    };

    // The de-fusing table: the standard file's fused tensor -> its canonical halves, in file row order.
    // Verified against the packed file: rows [0, a) are the first name, [a, a+b) the second, byte for byte.
    const int64_t N = g.n_embd, H = g.hc_dim();
    uint64_t experts_at = 0;
    for (int64_t l = 0; l < g.n_layers; ++l) {
        const std::string p = "blk." + std::to_string(l) + ".";
        Src s{}, up{}, down{};
        if (!find(p + "ffn_gate_exps.weight", s) || !find(p + "ffn_up_exps.weight", up) ||
            !find(p + "ffn_down_exps.weight", down)) {
            err = p + "ffn_gate_exps/ffn_up_exps/ffn_down_exps: a layer is missing its routed experts";
            return false;
        }
        // The routed experts stay in the GGUF; native_experts.txt is an index into them (v2 line: no shard column,
        // which means "the --native file" - shard 0 here, since that is the file the engine is handed).
        {
            const uint64_t ne = (uint64_t) g.n_expert;
            const uint64_t gb = tensor_bytes(*s.t) / ne, ub = tensor_bytes(*up.t) / ne, db = tensor_bytes(*down.t) / ne;
            b.experts.push_back(std::to_string(l) + " " + std::to_string(s.t->type) + " " +
                                std::to_string(down.t->type) + " " + std::to_string(experts_at) + " " +
                                std::to_string(gb + ub + db) + " " + std::to_string(at(s)) + " " +
                                std::to_string(at(up)) + " " + std::to_string(at(down)));
            experts_at += (gb + ub + db) * ne;
        }
        // The tensors of this layer, by the file's own names, in the file's own order.
        for (size_t si = 0; si < files.size(); ++si) {
            for (const auto& t : files[si]->tensors()) {
                int64_t layer = -1;
                std::string suffix;
                split_name(t.name, layer, suffix);
                if (layer != l || suffix.find("_exps.") != std::string::npos) continue;
                const uint64_t bytes = tensor_bytes(t);
                if (!bytes) { err = t.name + ": no known block geometry"; return false; }
                const uint64_t off = files[si]->data_start() + t.offset;
                if (suffix == "attn_qkv_gate.weight") {
                    // [N, ssm_conv_channels + ssm_value_dim]: qkv rows first, then the output gate
                    b.emit(p + "attn_qkv.weight", (int) si, t, off, N, g.ssm_conv_channels, 0, bytes);
                    b.emit(p + "attn_gate.weight", (int) si, t, off, N, g.ssm_value_dim, g.ssm_conv_channels, bytes);
                } else if (suffix == "ssm_beta_alpha.weight") {
                    b.emit(p + "ssm_beta.weight", (int) si, t, off, N, g.ssm_v_heads, 0, bytes);
                    b.emit(p + "ssm_alpha.weight", (int) si, t, off, N, g.ssm_v_heads, g.ssm_v_heads, bytes);
                } else if (suffix == "hc_attn_down_inject.weight" || suffix == "hc_ffn_down_inject.weight") {
                    const std::string base = suffix.substr(0, suffix.size() - std::string("_down_inject.weight").size());
                    b.emit(p + base + "_down.weight", (int) si, t, off, H, g.hc_lr, 0, bytes);
                    b.emit(p + base + "_inject.weight", (int) si, t, off, H, g.hc, g.hc_lr, bytes);
                } else {
                    const int64_t ne0 = (int64_t) t.shape[0];
                    const int64_t ne1 = t.shape.size() > 1 ? (int64_t) t.shape[1] : 0;
                    b.emit(t.name, (int) si, t, off, ne0, ne1, 0, bytes);
                }
                if (!b.err.empty()) { err = b.err; return false; }
            }
        }
    }
    // Globals: the embeddings, the output head and the hyper-connection mixer around it.  The token embedding
    // lives in shard 0 and `per_layer_token_embd` (the PLE table) in the last one, so this walks every shard.
    for (size_t i = 0; i < files.size(); ++i)
        for (const auto& t : files[i]->tensors()) {
            int64_t layer = -1;
            std::string suffix;
            split_name(t.name, layer, suffix);
            if (layer >= 0) continue;
            // The PLE table is not a dense weight: the reader maps it from its own shard (--ple-gguf), and a row
            // here would make the arena claim it.  tools/iq_pack.py left it out for the same reason.
            if (t.name == "per_layer_token_embd.weight") continue;
            const uint64_t bytes = tensor_bytes(t);
            if (!bytes) continue;
            const int64_t ne0 = (int64_t) t.shape[0];
            const int64_t ne1 = t.shape.size() > 1 ? (int64_t) t.shape[1] : 0;
            b.emit(t.name, (int) i, t, files[i]->data_start() + t.offset, ne0, ne1, 0, bytes);
            if (!b.err.empty()) { err = b.err; return false; }
        }

    // ---- write
    const std::string index = dir + "/index.txt";
    std::FILE* f = std::fopen(index.c_str(), "wb");
    if (!f) { err = "cannot write " + index; return false; }
    std::string shard_col;
    for (size_t i = 0; i < shards.size(); ++i) shard_col += (i ? "|" : "") + shards[i];
    std::fprintf(f, "# strata pack index v3\n");
    std::fprintf(f, "# align %d pool %llu tensors %zu\n", kAlign, (unsigned long long) b.cursor, b.rows.size());
    std::fprintf(f, "# shards %s\n", shard_col.c_str());
    for (const Row& r : b.rows)
        std::fprintf(f,
                     "%s %d %d %llu %llu %llu %llu %lld %lld %d %d %d %d %d %llu %llu %llu %d %d\n",
                     r.name.c_str(), r.file, r.kind, (unsigned long long) r.src_off, (unsigned long long) r.src_bytes,
                     (unsigned long long) r.dst_off, (unsigned long long) r.dst_bytes, (long long) r.ne0,
                     (long long) r.ne1, r.code_bits, r.code_bias, r.group_elems, r.codebook, r.has_offset,
                     (unsigned long long) r.codes_bytes, (unsigned long long) r.scales_bytes,
                     (unsigned long long) r.offset_bytes, r.scales_fp16, r.act_kind);
    std::fclose(f);

    const std::string ex = dir + "/native_experts.txt";
    std::FILE* e = std::fopen(ex.c_str(), "wb");
    if (!e) { err = "cannot write " + ex; return false; }
    std::fprintf(e, "# strata native experts v2 (n_expert %lld): the routed experts, indexed into the GGUF shards\n",
                 (long long) g.n_expert);
    for (const std::string& line : b.experts) std::fprintf(e, "%s\n", line.c_str());
    std::fclose(e);
    return true;
}

bool manifest_is_current(const std::vector<std::string>& shards, const std::string& dir) {
    std::FILE* f = std::fopen((dir + "/index.txt").c_str(), "rb");
    if (!f) return false;
    char line[4096];
    std::string want;
    for (size_t i = 0; i < shards.size(); ++i) want += (i ? "|" : "") + shards[i];
    bool ok = false;
    while (std::fgets(line, sizeof line, f)) {
        if (line[0] != '#') break;
        if (std::strncmp(line, "# shards ", 9) == 0) {
            std::string got(line + 9);
            while (!got.empty() && (got.back() == '\n' || got.back() == '\r')) got.pop_back();
            ok = got == want;
            break;
        }
    }
    std::fclose(f);
    return ok;
}

}  // namespace strata::core
