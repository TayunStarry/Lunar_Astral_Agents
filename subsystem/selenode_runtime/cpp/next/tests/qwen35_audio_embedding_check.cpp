// Verifies ASR features -> Qwen3.5 audio connector embedding, without ASR
// decoding or text-quality evaluation. Loads only the audio tower/adapter.
#include "model/qwen3asr_audio.h"
#include "model/qwen35_audio_adapter.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <vector>

int main(int argc, char** argv) {
    if (argc != 5 && argc != 7) {
        std::fprintf(stderr,
                     "usage: qwen35_audio_embedding_check asr_mmproj.gguf "
                     "adapter.gguf input.f32 expected_target_dim [--features frames]\n");
        return 2;
    }
    const bool features_only = argc == 7 && std::string(argv[5]) == "--features";
    const int feature_frames = features_only ? std::atoi(argv[6]) : 0;
    selenode::model::Qwen3ASRAudioEncoder asr;
    auto status = asr.load(argv[1], "cpu", 4);
    if (!status.ok()) {
        std::fprintf(stderr, "ASR load: %s\n", status.message.c_str());
        return 1;
    }
    selenode::model::Qwen35AudioAdapter adapter;
    status = adapter.load(argv[2], asr.feature_dim(), std::atoi(argv[4]), 4);
    if (!status.ok()) {
        std::fprintf(stderr, "adapter load: %s\n", status.message.c_str());
        return 1;
    }
    FILE* file = std::fopen(argv[3], "rb");
    if (file == nullptr) return 2;
    std::fseek(file, 0, SEEK_END);
    const long bytes = std::ftell(file);
    std::fseek(file, 0, SEEK_SET);
    std::vector<float> pcm(static_cast<size_t>(bytes) / sizeof(float));
    const size_t read = std::fread(pcm.data(), sizeof(float), pcm.size(), file);
    std::fclose(file);
    if (read != pcm.size() || pcm.empty()) {
        std::fprintf(stderr, "invalid raw PCM\n");
        return 1;
    }
    std::vector<float> source;
    int frames = 0;
    if (features_only) {
        if (pcm.size() != static_cast<size_t>(feature_frames) * asr.feature_dim()) {
            std::fprintf(stderr, "feature file size mismatch: floats=%zu frames=%d dim=%d\n",
                         pcm.size(), feature_frames, asr.feature_dim());
            return 1;
        }
        source = std::move(pcm);
        frames = feature_frames;
    } else {
        status = asr.encode(pcm.data(), static_cast<int>(pcm.size()), &source, &frames);
        if (!status.ok()) {
            std::fprintf(stderr, "ASR encode: %s\n", status.message.c_str());
            return 1;
        }
    }
    std::vector<float> embedded;
    status = adapter.project(source.data(), frames, asr.feature_dim(), &embedded);
    if (!status.ok()) {
        std::fprintf(stderr, "project: %s\n", status.message.c_str());
        return 1;
    }
    int finite = 0;
    for (float value : embedded) finite += std::isfinite(value) ? 1 : 0;
    if (finite != static_cast<int>(embedded.size())) {
        std::fprintf(stderr, "non-finite embedding values\n");
        return 1;
    }
    std::printf("PASS asr_dim=%d frames=%d target_dim=%d values=%zu finite=%d\n",
                asr.feature_dim(), frames, adapter.target_dim(), embedded.size(), finite);
    return 0;
}
