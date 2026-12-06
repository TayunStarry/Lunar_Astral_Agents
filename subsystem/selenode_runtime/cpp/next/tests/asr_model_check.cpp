// ASR 模型层验收：直接装载 Qwen3VLModel 的音频通道并转写 WAV。
//
// 与 asr_check（DLL 级 ABI 对照）互补：本程序只链接 selenode_core，
// 不经过媒体层，用于长音频（>8s）回归与新旧引擎的文本对照。
//
// 用法: asr_model_check <model.gguf> <mmproj.gguf> <audio.wav> [cpu|cuda]
#include "selenode/model/qwen3vl.h"

#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 4) {
        std::printf("用法: asr_model_check <model.gguf> <mmproj.gguf> <audio.wav> [cpu|cuda]\n");
        return 2;
    }

    std::ifstream in(argv[3], std::ios::binary);
    if (!in) {
        std::printf("无法读取音频: %s\n", argv[3]);
        return 1;
    }
    const std::vector<uint8_t> wav((std::istreambuf_iterator<char>(in)),
                                   std::istreambuf_iterator<char>());
    if (wav.empty()) {
        std::printf("音频为空: %s\n", argv[3]);
        return 1;
    }

    selenode::channel::LoadConfig cfg;
    cfg.model_path = argv[1];
    cfg.mmproj_path = argv[2];
    cfg.backend = argc > 4 ? argv[4] : "cpu";
    cfg.n_ctx = 4096;
    cfg.n_batch = 2048;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    cfg.flash_attn = true;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";

    selenode::model::Qwen3VLModel model;
    const selenode::channel::Status st = model.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("backend=%s\n", model.backend().c_str());

    std::string text;
    const selenode::channel::Status ts =
        model.transcribe(wav.data(), wav.size(), &text);
    if (!ts.ok()) {
        std::printf("转写失败: %s\n", ts.message.c_str());
        return 1;
    }
    std::printf("asr: %s\n", text.empty() ? "FAIL（空文本）" : "PASS");
    std::printf("text: %s\n", text.c_str());
    return text.empty() ? 1 : 0;
}
