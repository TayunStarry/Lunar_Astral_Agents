#include "model/model_factory.h"

#include "foundation/gguf_file.h"
#include "model/gemma4.h"
#include "model/qwen3.h"
#include "model/qwen35.h"
#include "model/qwen36.h"
#include "model/qwen3vl.h"
#include "model/qwen4exp.h"

#include <cstdio>

namespace selenode::model {

std::unique_ptr<channel::TextChannel> create_text_channel(const std::string& model_path,
                                                          std::string* error) {
    std::string open_error;
    auto file = GgufFile::open(model_path, &open_error);
    if (!file) {
        *error = open_error;
        return nullptr;
    }
    const std::string arch = file->kv_str("general.architecture");
    if (arch == "qwen3") {
        return std::make_unique<Qwen3Model>();
    }
    if (arch == "qwen35") {
        return std::make_unique<Qwen35Model>();
    }
    // Qwen3.6-35B-A3B：由 Strata 的 q36 引擎承载（cpp/operator/src/qwen35），本库只做行协议与分词。
    if (arch == "qwen35moe") {
        return std::make_unique<Qwen36Channel>();
    }
    if (arch == "qwen4exp") {
        return std::make_unique<Qwen4ExpChannel>();
    }
    if (arch == "gemma4") {
        return std::make_unique<Gemma4Model>();
    }
    if (arch == "qwen3vl") {
        return std::make_unique<Qwen3VLModel>();
    }
    *error = "不支持的模型架构: " + arch;
    return nullptr;
}

} // namespace selenode::model
