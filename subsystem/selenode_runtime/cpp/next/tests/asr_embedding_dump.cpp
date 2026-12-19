// 开发数值参考：导出 Qwen3-ASR 音频编码器的 [tokens,1024] F32 特征。
// 仅用于开发期数值对齐，不参与产品运行时。
#include "model/qwen3asr_audio.h"

#include <cstdint>
#include <cstdio>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    if (argc != 4) {
        std::fprintf(stderr, "usage: asr_embedding_dump mmproj.gguf input.wav output.f32\n");
        return 2;
    }
    std::ifstream in(argv[2], std::ios::binary);
    std::vector<uint8_t> wav((std::istreambuf_iterator<char>(in)), {});
    std::vector<float> pcm;
    if (!selenode::model::Qwen3ASRAudioEncoder::decode_wav(wav.data(), wav.size(), &pcm)) {
        std::fprintf(stderr, "decode_wav failed\n");
        return 1;
    }
    selenode::model::Qwen3ASRAudioEncoder encoder;
    auto st = encoder.load(argv[1], "cpu", 8);
    if (!st.ok()) {
        std::fprintf(stderr, "load: %s\n", st.message.c_str());
        return 1;
    }
    std::vector<float> out;
    int tokens = 0;
    st = encoder.encode(pcm.data(), static_cast<int>(pcm.size()), &out, &tokens);
    if (!st.ok()) {
        std::fprintf(stderr, "encode: %s\n", st.message.c_str());
        return 1;
    }
    FILE* f = std::fopen(argv[3], "wb");
    if (!f) return 1;
    std::fwrite(out.data(), sizeof(float), out.size(), f);
    std::fclose(f);
    std::printf("{\"tokens\":%d,\"width\":%d,\"floats\":%zu,\"pcm\":%zu}\n",
                tokens, encoder.feature_dim(), out.size(), pcm.size());
    return 0;
}
