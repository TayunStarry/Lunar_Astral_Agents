// Prints the Qwen3.5 token-array fingerprint used by the Engram index.
#include "foundation/gguf_file.h"
#include "model/qwen35.h"

#include <cstdio>

int main(int argc, char** argv) {
    if (argc != 2) {
        std::fprintf(stderr, "usage: qwen35_token_fingerprint model.gguf\n");
        return 2;
    }
    std::string error;
    auto file = selenode::GgufFile::open(argv[1], &error);
    if (!file) {
        std::fprintf(stderr, "%s\n", error.c_str());
        return 1;
    }
    const uint64_t fingerprint = selenode::model::Qwen35Model::tokenizer_fingerprint(*file);
    std::printf("%016llx tokens=%zu\n", static_cast<unsigned long long>(fingerprint),
                file->arr_n("tokenizer.ggml.tokens"));
    return fingerprint == 0 ? 1 : 0;
}
