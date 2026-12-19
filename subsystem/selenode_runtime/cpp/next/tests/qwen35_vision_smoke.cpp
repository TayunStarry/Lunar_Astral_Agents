// Development-only Qwen3.5 vision forward smoke. This exercises the existing
// Selenode Qwen35Model and its native image embedding path; it is not a
// product runtime or a quality benchmark.
#include "media/media.h"
#include "model/qwen35.h"

#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#endif

using namespace selenode;

std::string read_utf8_file(const std::string& path) {
    std::ifstream in(path, std::ios::binary);
    if (!in) return {};
    return std::string(std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>());
}

int main(int argc, char** argv) {
    if (argc < 4) {
        std::fprintf(stderr,
                     "usage: qwen35_vision_smoke model.gguf mmproj.gguf image.png "
                     "[max_tokens] [prompt_utf8_file]\n");
        return 2;
    }
    const std::string model_path = argv[1];
    const std::string mmproj_path = argv[2];
    const std::string image_path = argv[3];
    const int max_tokens = argc > 4 ? std::atoi(argv[4]) : 192;
    std::string question =
        "Describe only visible facts: objects, colors, shapes, positions and readable text. "
        "Do not infer unseen objects.";
    if (argc > 5) {
        question = read_utf8_file(argv[5]);
        while (!question.empty() &&
               (question.back() == '\n' || question.back() == '\r')) {
            question.pop_back();
        }
        if (question.empty()) {
            std::fprintf(stderr, "prompt file is empty: %s\n", argv[5]);
            return 2;
        }
    }

    selenode::media::MediaFrames decoded;
    selenode::media::MediaRequest decode_request;
    decode_request.source = image_path;
    auto decode_status = selenode::media::LoadFrames(decode_request, &decoded);
    if (!decode_status.ok() || decoded.frames.empty()) {
        std::fprintf(stderr, "image decode failed: %s\n", decode_status.message.c_str());
        return 1;
    }
    const auto& bitmap = decoded.frames.front();

    model::Qwen35Model model;
    channel::LoadConfig cfg;
    cfg.model_path = model_path;
    cfg.mmproj_path = mmproj_path;
    cfg.backend = "cpu";
    cfg.n_ctx = 4096;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 4;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";
    channel::Status st = model.load(cfg);
    if (!st.ok()) {
        std::fprintf(stderr, "load failed: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("loaded layers=%d hidden=%d vocab=%d vision=%d\n", model.config().n_layers,
                model.config().n_embd, model.config().n_vocab, model.supports_vision() ? 1 : 0);

    channel::ImageInput image{bitmap.pixels.data(), bitmap.width, bitmap.height};
    channel::MediaEmbedding image_embedding;
    st = model.encode_image(image, &image_embedding);
    if (!st.ok()) {
        std::fprintf(stderr, "encode_image failed: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("image tokens=%d grid=%dx%d values=%zu\n", image_embedding.n_tokens,
                image_embedding.grid_w, image_embedding.grid_h, image_embedding.values.size());

    channel::MediaTokens tokens;
    st = model.media_tokens(&tokens);
    if (!st.ok()) {
        std::fprintf(stderr, "media_tokens failed: %s\n", st.message.c_str());
        return 1;
    }

    const std::string prompt =
        "<|im_start|>system\nYou are a helpful assistant.<|im_end|>\n"
        "<|im_start|>user\n";
    std::vector<int32_t> ids;
    st = model.tokenize_ex(prompt, false, true, &ids);
    if (!st.ok()) {
        std::fprintf(stderr, "prompt tokenization failed: %s\n", st.message.c_str());
        return 1;
    }
    ids.push_back(tokens.begin);
    image_embedding.token_offset = static_cast<int>(ids.size());
    ids.insert(ids.end(), image_embedding.n_tokens, tokens.placeholder);
    ids.push_back(tokens.end);
    const std::string suffix =
        question + "<|im_end|>\n"
        "<|im_start|>assistant\n";
    std::vector<int32_t> suffix_ids;
    st = model.tokenize_ex(suffix, false, true, &suffix_ids);
    if (!st.ok()) {
        std::fprintf(stderr, "suffix tokenization failed: %s\n", st.message.c_str());
        return 1;
    }
    ids.insert(ids.end(), suffix_ids.begin(), suffix_ids.end());

    channel::GenerateRequest generate_request;
    generate_request.prompt_tokens = ids;
    generate_request.media.push_back(std::move(image_embedding));
    generate_request.max_tokens = max_tokens;
    generate_request.sampling.temperature = 0.0f;
    generate_request.sampling.top_k = 1;
    generate_request.sampling.top_p = 1.0f;
    generate_request.cache_priority = 0;
    channel::GenerateResult result;
    st = model.generate(generate_request, &result);
    if (!st.ok()) {
        std::fprintf(stderr, "generate failed: %s\n", st.message.c_str());
        return 1;
    }
    std::string text;
    for (int32_t id : result.tokens) {
        std::string piece;
        if (model.token_piece(id, &piece).ok()) text += piece;
    }
    std::printf("finish=%s prompt=%d generated=%zu prefill_ms=%.1f decode_ms=%.1f\n%s\n",
                result.stop.c_str(), result.prompt_tokens, result.tokens.size(),
                result.prefill_ms, result.gen_ms, text.c_str());
    return 0;
}
