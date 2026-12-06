// 权重类型白名单验收：构造最小 GGUF，验证装载阶段拒绝白名单外的张量类型。
//
// 用例：
//   1) token_embd.weight 使用 Q3_K（不在白名单）→ 装载失败，错误信息包含张量名与实际类型；
//   2) 同样结构换成 F16（在白名单）→ 不再报类型错误，而是继续走到缺张量检查。
#include "selenode/model/qwen3.h"

#include "selenode_kernel.h"

#include <cstdint>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

namespace {

using selenode::channel::LoadConfig;
using selenode::channel::Status;
using selenode::model::Qwen3Model;

template <typename T>
void put(std::string* out, T value) {
    out->append(reinterpret_cast<const char*>(&value), sizeof(value));
}

void put_string(std::string* out, const std::string& text) {
    put<uint64_t>(out, static_cast<uint64_t>(text.size()));
    out->append(text);
}

void put_kv_u32(std::string* out, const char* key, uint32_t value, uint64_t* count) {
    put_string(out, key);
    put<uint32_t>(out, /*GGUF_TYPE_UINT32=*/4);
    put<uint32_t>(out, value);
    ++*count;
}

void put_kv_str(std::string* out, const char* key, const std::string& value, uint64_t* count) {
    put_string(out, key);
    put<uint32_t>(out, /*GGUF_TYPE_STRING=*/8);
    put_string(out, value);
    ++*count;
}

// 写一个只含 token_embd.weight 的最小 qwen3 GGUF。
bool write_gguf(const std::filesystem::path& path, sn_type type) {
    const int64_t ne0 = 256;
    const int64_t ne1 = 2;
    const size_t row = sn_row_size(type, ne0);
    if (row == 0) {
        std::printf("类型 %s 的 row size 为 0\n", sn_type_name(type));
        return false;
    }
    const size_t data_bytes = row * static_cast<size_t>(ne1);

    std::string meta;
    std::string info;
    uint64_t n_kv = 0;

    put_kv_str(&meta, "general.architecture", "qwen3", &n_kv);
    put_kv_u32(&meta, "qwen3.block_count", 1, &n_kv);
    put_kv_u32(&meta, "qwen3.embedding_length", 8, &n_kv);
    put_kv_u32(&meta, "qwen3.feed_forward_length", 8, &n_kv);
    put_kv_u32(&meta, "qwen3.attention.head_count", 1, &n_kv);
    put_kv_u32(&meta, "qwen3.attention.head_count_kv", 1, &n_kv);
    put_kv_u32(&meta, "qwen3.attention.key_length", 8, &n_kv);
    put_kv_u32(&meta, "qwen3.context_length", 64, &n_kv);
    put_kv_u32(&meta, "general.alignment", 32, &n_kv);

    put_string(&info, "token_embd.weight");
    put<uint32_t>(&info, 2);  // n_dims
    put<uint64_t>(&info, static_cast<uint64_t>(ne0));
    put<uint64_t>(&info, static_cast<uint64_t>(ne1));
    put<uint32_t>(&info, static_cast<uint32_t>(type));
    put<uint64_t>(&info, 0);  // offset

    std::string header;
    header.append("GGUF", 4);
    put<uint32_t>(&header, 3);  // version
    put<uint64_t>(&header, 1);  // n_tensors
    put<uint64_t>(&header, n_kv);
    header.append(meta);
    header.append(info);
    const size_t aligned = (header.size() + 31) / 32 * 32;
    header.append(aligned - header.size(), '\0');

    std::ofstream out(path, std::ios::binary | std::ios::trunc);
    if (!out) {
        std::printf("无法写入 %s\n", path.string().c_str());
        return false;
    }
    out.write(header.data(), static_cast<std::streamsize>(header.size()));
    const std::vector<char> zeros(data_bytes, '\0');
    out.write(zeros.data(), static_cast<std::streamsize>(zeros.size()));
    return out.good();
}

Status load_with(const std::filesystem::path& path, int* outcome) {
    LoadConfig cfg;
    cfg.model_path = path.string();
    cfg.backend = "cpu";
    cfg.n_ctx = 64;
    cfg.n_batch = 64;
    cfg.n_ubatch = 64;
    cfg.threads = 2;
    Qwen3Model model;
    *outcome = 0;
    return model.load(cfg);
}

} // namespace

int main() {
    const std::filesystem::path dir = std::filesystem::temp_directory_path() / "selenode_type_check";
    std::error_code ec;
    std::filesystem::create_directories(dir, ec);

    int failures = 0;

    // 1) 白名单外：Q3_K 必须被拒绝，且错误信息带张量名与类型名。
    const std::filesystem::path bad = dir / "bad_q3k.gguf";
    int outcome = 0;
    if (!write_gguf(bad, SN_TYPE_Q3_K)) {
        return 1;
    }
    const Status bad_st = load_with(bad, &outcome);
    const std::string expect_name = "token_embd.weight";
    const std::string expect_type = sn_type_name(SN_TYPE_Q3_K);
    std::printf("Q3_K 装载结果: %s | %s\n", bad_st.ok() ? "接受" : "拒绝",
                bad_st.message.c_str());
    if (bad_st.ok()) {
        std::printf("  FAIL: 白名单外类型被接受\n");
        ++failures;
    } else if (bad_st.message.find(expect_name) == std::string::npos ||
               bad_st.message.find(expect_type) == std::string::npos) {
        std::printf("  FAIL: 错误信息缺少张量名(%s)或类型名(%s)\n", expect_name.c_str(),
                    expect_type.c_str());
        ++failures;
    }

    // 2) 白名单内：F16 不应触发类型错误，应继续走到缺张量检查。
    const std::filesystem::path good = dir / "ok_f16.gguf";
    if (!write_gguf(good, SN_TYPE_F16)) {
        return 1;
    }
    const Status good_st = load_with(good, &outcome);
    std::printf("F16 装载结果: %s | %s\n", good_st.ok() ? "接受" : "拒绝",
                good_st.message.c_str());
    if (good_st.message.find("权重类型不受支持") != std::string::npos) {
        std::printf("  FAIL: 白名单内类型被误判\n");
        ++failures;
    }

    std::error_code remove_ec;
    std::filesystem::remove_all(dir, remove_ec);

    std::printf("权重类型白名单验收失败 %d 项\n", failures);
    return failures == 0 ? 0 : 1;
}
