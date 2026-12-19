// Synthetic Qwen3.5 Engram format/math check. No trained experience quality claim.
#include "model/qwen35_engram.h"

#include <cmath>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <string>
#include <vector>

using selenode::model::Qwen35Engram;

namespace {

template <typename T>
void put(std::ofstream& out, const T& value) {
    out.write(reinterpret_cast<const char*>(&value), sizeof(T));
}

std::string make_index(const std::string& path, int vocab, int hidden, uint64_t fingerprint,
                       uint32_t records) {
    std::ofstream out(path, std::ios::binary | std::ios::trunc);
    out.write("Q35ENG1\0", 8);
    put(out, uint32_t{1});
    put(out, uint32_t{72});
    put(out, int32_t{vocab});
    put(out, int32_t{hidden});
    put(out, uint32_t{3});
    put(out, uint32_t{0});
    put(out, fingerprint);
    put(out, uint64_t{records});
    put(out, static_cast<uint32_t>(hidden));
    put(out, uint32_t{0});
    put(out, 0.0f);
    put(out, 0.0f);
    put(out, 0.0f);
    put(out, 1.0f);  // order-3 weight
    std::vector<float> gate(static_cast<size_t>(hidden), 0.0f);
    out.write(reinterpret_cast<const char*>(gate.data()),
              static_cast<std::streamsize>(gate.size() * sizeof(float)));
    // context [10,11,12] -> target 20 count 3, target 21 count 1.
    for (uint32_t i = 0; i < records; ++i) {
        put(out, uint8_t{3});
        put(out, int32_t{10});
        put(out, int32_t{11});
        put(out, int32_t{12});
        put(out, int32_t{20 + static_cast<int32_t>(i)});
        put(out, static_cast<uint64_t>(i == 0 ? 3 : 1));
    }
    return path;
}

bool close(float a, float b, float eps = 1e-5f) { return std::fabs(a - b) <= eps; }

}  // namespace

int main() {
    constexpr int kVocab = 248320;
    constexpr int kHidden = 8;
    constexpr uint64_t kFingerprint = 0x123456789abcdef0ull;
    const std::string path = "qwen35-engram-synthetic.bin";
    make_index(path, kVocab, kHidden, kFingerprint, 2);

    Qwen35Engram engram;
    auto status = engram.load(path, kVocab, kHidden, kFingerprint);
    if (!status.ok()) {
        std::fprintf(stderr, "load: %s\n", status.message.c_str());
        return 1;
    }
    std::vector<float> hidden(kHidden, 0.0f);
    std::vector<float> logits(kVocab, 0.0f);
    logits[100] = 0.0f;
    Qwen35Engram::Context context = {10, 11, 12};
    Qwen35Engram::Stats stats;
    engram.apply(context, hidden.data(), logits.data(), kVocab, &stats);
    if (stats.hits != 1 || stats.entries != 2 || stats.rows != 1 ||
        stats.top1_changed != 1 || !close(logits[20], 0.375f) ||
        !close(logits[21], 0.125f) || !close(logits[100], 0.0f)) {
        std::fprintf(stderr,
                     "fusion failed hits=%llu entries=%llu changed=%llu l20=%g l21=%g\n",
                     static_cast<unsigned long long>(stats.hits),
                     static_cast<unsigned long long>(stats.entries),
                     static_cast<unsigned long long>(stats.top1_changed), logits[20], logits[21]);
        return 1;
    }

    // A different context must leave every logit bit-identical.
    auto untouched = logits;
    Qwen35Engram::Context miss = {10, 11, 99};
    engram.apply(miss, hidden.data(), logits.data(), kVocab, &stats);
    if (std::memcmp(untouched.data(), logits.data(), logits.size() * sizeof(float)) != 0) {
        std::fprintf(stderr, "miss changed logits\n");
        return 1;
    }

    Qwen35Engram wrong_vocab;
    status = wrong_vocab.load(path, 151936, kHidden, kFingerprint);
    if (status.ok()) {
        std::fprintf(stderr, "old 151936 vocab was accepted\n");
        return 1;
    }
    Qwen35Engram wrong_fp;
    status = wrong_fp.load(path, kVocab, kHidden, kFingerprint ^ 1);
    if (status.ok()) {
        std::fprintf(stderr, "wrong tokenizer fingerprint was accepted\n");
        return 1;
    }
    std::printf("PASS qwen35 engram records=%llu hits=%llu entries=%llu gate=0.5\n",
                static_cast<unsigned long long>(engram.records()),
                static_cast<unsigned long long>(stats.hits),
                static_cast<unsigned long long>(stats.entries));
    return 0;
}
